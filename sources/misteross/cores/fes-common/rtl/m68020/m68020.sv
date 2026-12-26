// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: registers, addressing, instruction sequencing and exceptions.
//
// Written from Motorola's manuals. No RTL or microcode from another core is
// used. README.md says what is known to differ from the real part.
//
// One clock, two enables, as for the FES 68000: clk_en_p marks the rising edges
// of the CPU clock and clk_en_n the falling ones. They have to alternate.
// Everything but the bus pins moves at clk_en_p.
//
// The sequencer does one step per CPU clock. r.budget holds the clocks that the
// manual gives the instruction; the last step, S_FIN, waits until they are
// used up. Clocks that the instruction has to wait for the bus or for its own
// words come on top.
// The helper functions of the sequencer are called from its always_comb only.
// verilator lint_off MULTIDRIVEN
module m68020
    import m68020_pkg::*;
(
    input  logic        clk,
    input  logic        rst,            // synchronous power-on reset
    input  logic        clk_en_p, clk_en_n,

    output logic [31:0] addr,           // a 68EC020 has the lower 24 lines
    output logic [2:0]  fc,
    output logic [1:0]  siz,            // 01 byte, 10 word, 11 three bytes, 00 long word
    output logic        as_n, ds_n,
    output logic        rw,             // 1 = read
    output logic        rmc_n,
    input  logic [31:0] data_in,
    output logic [31:0] data_out,
    output logic        data_oe,
    input  logic [1:0]  dsack_n,        // {DSACK1, DSACK0}: 00 32 bits, 01 16 bits, 10 8 bits
    input  logic        berr_n, avec_n,
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n,
    output logic        bus_oe,         // low while another master has the bus
    input  logic        cdis_n,         // low disables the cache
    input  logic        reset_in_n, halt_in_n,
    output logic        reset_out,      // the RESET instruction, active high
    output logic        halt_out        // double bus fault
);
    typedef enum logic [6:0] {
        S_START, S_EA0, S_EA1, S_EAX, S_EABD, S_EAOD, S_EXEC, S_RDI, S_RDW, S_WRI, S_FIN, S_MVD,
        S_TM1, S_TM2, S_MD, S_MD2, S_MML, S_MMS, S_MME, S_MPR, S_MPW, S_RTS, S_RTR, S_LINK, S_UNLK,
        S_CK1, S_CK2, S_CAS1, S_C2A, S_C2B, S_C2C, S_C2D, S_C2W, S_TAS1, S_BF0, S_BF1, S_BF2, S_BF4,
        S_BF5, S_BF6, S_MVS, S_STOP, S_RSTI, S_BKPT,
        S_RTE0, S_RTE1, S_RTE2, S_RTE3, S_RTB0, S_RTB1, S_RTB2, S_RTB3,
        S_J1, S_J0, S_INT, S_X0, S_X1, S_X2, S_X3, S_X4, S_X5, S_RES0, S_RES1, S_RES2, S_HALT
    } state_t;

    typedef struct {
        state_t      st, ret;           // ret: where a bus cycle goes on
        logic [15:0] ir;
        dec_t        d;
        logic [31:0] ipc;               // address of the instruction
        logic [31:0] ea, m, m2, ext;    // address, operands, words after the opcode
        logic        eapc;              // the operand is in program space
        logic        e2, e2_done;       // working on MOVE's destination
        logic [15:0] fx;                // full format extension word
        logic [31:0] xi;                // scaled index
        logic signed [8:0] budget;
        // Bus cycle that waits for its turn.
        logic [31:0] rqa, rqd;
        logic [2:0]  rqn, rqfc;
        logic        lock;
        // Status.
        logic        t1, t0, s, ms;
        logic [2:0]  im;
        logic [4:0]  ccr;
        logic [31:0] vbr, caar;
        logic [1:0]  cacr;
        logic [2:0]  sfc, dfc;
        // Instruction helpers.
        logic [15:0] mask;
        logic [9:0]  cnt;
        logic        mmv;               // m holds a word for register mmr
        logic [3:0]  mmr;
        logic [3:0]  index;             // MOVEM's index register
        logic [31:0] bfo;               // bit field offset
        logic [5:0]  bfw;
        logic [39:0] bf;
        logic        pw;                // a second register write, done in S_FIN
        logic [3:0]  pwr;
        logic [31:0] pwd;
        // Exceptions.
        logic [7:0]  vec;
        logic [3:0]  fmt;
        logic [31:0] xpc;
        logic [15:0] srs, ssw;
        logic [31:0] fa, fd;            // fault address and write data
        logic        intr, g0, trace, trace_flow, flow;
        logic [2:0]  lvl;
        // Address registers changed so far, to undo them after a bus error.
        logic [1:0]  je;
        logic [3:0]  jr0, jr1;
        logic [31:0] jd0, jd1;
    } reg_t;
    reg_t r, n;
    localparam dec_t IDLE = '{cls: C_NOP, op: A_MOVE, size: SZ_L, eam: E_NONE, pre: P_NONE, asel: O_E, bx: 1'b0,
        bxa: 1'b0, dst: D_NONE, asext: 1'b0, priv: 1'b0, vec: 8'd0, t: 7'd0, cea: 1'b0};

    wire ce = clk_en_p;

    // Interrupt level, seen the same way at two clocks in a row. --------------------
    logic [2:0] ipl_a, ipl_b, level, level_q;
    logic       nmi, nmi_ack;
    always_ff @(posedge clk)
        if (rst) begin ipl_a <= '0; ipl_b <= '0; level <= '0; level_q <= '0; nmi <= 1'b0; end
        else if (ce) begin
            ipl_a <= ~ipl_n; ipl_b <= ipl_a;
            if (ipl_a == ipl_b) level <= ipl_b;
            level_q <= level;
            if (nmi_ack) nmi <= 1'b0;
            else if (level == 3'd7 && level_q != 3'd7) nmi <= 1'b1;
        end
    wire int_due = level > r.im || nmi;

    logic [1:0] rst_pins;
    logic       cpu_rst;
    always_ff @(posedge clk)
        if (rst) begin rst_pins <= 2'b11; cpu_rst <= 1'b1; end
        else begin
            if (clk_en_n) rst_pins <= {rst_pins[0], !reset_in_n && !reset_out};
            cpu_rst <= &rst_pins;
        end

    // Prefetch, bus, decoder. -------------------------------------------------------
    logic        flush, cclear, centry;
    logic [31:0] flush_pc, pcq;
    logic [1:0]  tk, qe;
    logic [15:0] q0, q1;
    logic [2:0]  qn, if_fc;
    logic        if_req, if_avail, if_done, if_err;
    logic [31:0] if_addr, rdata;
    logic       fetching;
    m68020_fetch fetch (.clk, .rst(cpu_rst), .ce, .flush, .flush_pc, .flush_super(n.s), .take(tk), .q0, .q1, .qe, .qn,
        .pc(pcq), .busy(fetching), .enable(r.cacr[0] && cdis_n), .freeze(r.cacr[1]), .clear(cclear), .clear_entry(centry),
        .entry(r.caar[7:2]), .req(if_req), .addr(if_addr), .fc(if_fc), .avail(if_avail), .done(if_done),
        .err(if_err), .data(rdata));

    logic        breq, bwe, block, biack, avail, bdone, berr, bextra, writing, autovec, wr_fault, wr_clear;
    logic [31:0] baddr, bdata, now_addr, f_addr, f_data;
    logic [2:0]  bn, bfc, now_left, f_fc, f_left;
    m68020_bus bus (.clk, .rst(cpu_rst), .clk_en_p, .clk_en_n, .req(breq), .we(bwe), .lock(block), .iack(biack),
        .addr(baddr), .nbytes(bn), .wdata(bdata), .fc(bfc), .avail, .done(bdone), .err(berr), .extra(bextra),
        .rdata, .autovec, .writing, .now_addr, .now_left, .wr_fault, .wr_fault_clear(wr_clear), .f_addr, .f_data, .f_fc, .f_left,
        .if_req, .if_addr, .if_fc, .if_avail, .if_done, .if_err,
        .a(addr), .pin_fc(fc), .siz, .as_n, .ds_n, .rw, .rmc_n, .d_out(data_out), .d_oe(data_oe), .bus_oe,
        .d_in(data_in), .dsack_n, .berr_n, .halt_n(halt_in_n), .br_n, .avec_n, .bg_n);

    dec_t dec;
    m68020_decode decode (.ir(r.st == S_BKPT ? r.m[15:0] : q0), .d(dec));

    // Registers. ----------------------------------------------------------------------
    // 0-7 D0-D7, 8-14 A0-A6, 15 USP, 16 ISP, 17 MSP.
    localparam logic [4:0] P_USP = 5'd15, P_ISP = 5'd16, P_MSP = 5'd17;
    logic [31:0] rf [18];
    logic [4:0]  pa, pb, px;
    logic [31:0] da, db, dx;
    logic        rfwe;
    logic [4:0]  rfwa;
    logic [31:0] rfwd;
    function automatic logic [4:0] phys(input logic [3:0] g);
        return g != 4'd15 || !r.s ? {1'b0, g} : r.ms ? P_MSP : P_ISP;
    endfunction
    assign {da, db, dx} = {rf[pa], rf[pb], rf[px]};
    always_ff @(posedge clk) if (ce && rfwe) rf[rfwa] <= rfwd;

    dec_t d;
    assign d = r.d;
    wire [2:0] rx = r.ir[11:9], ry = r.ir[2:0];
    wire [2:0] emode = r.e2 ? r.ir[8:6] : r.ir[5:3];
    wire [2:0] ereg  = r.e2 ? r.ir[11:9] : r.ir[2:0];
    wire       e_reg = r.ir[5:4] == 2'b00;                       // the operand is Dn or An
    // Shifts and bit fields keep something else in the place of the mode.
    wire       always_dn = d.asel == O_COUNT && d.cls == C_ALU;
    wire       reg_op = e_reg || always_dn;
    wire [3:0] e_name = {!always_dn && r.ir[3], ry};
    wire       first = r.st == S_START || r.st == S_EA0;
    wire [15:0] sr = {r.t1, r.t0, r.s, r.ms, 1'b0, r.im, 3'b000, r.ccr};

    // MOVEM: the lowest bit of the mask is next. For -(An) the mask is reversed.
    logic [3:0] mm_bit;
    always_comb begin
        mm_bit = 4'd0;
        for (int i = 15; i >= 0; i--) if (r.mask[i]) mm_bit = 4'(i);
    end
    wire       mm_pre = r.ir[5:3] == 3'd4;
    wire       mm_post = r.ir[5:3] == 3'd3;
    wire [3:0] mm_reg = mm_pre ? ~mm_bit : mm_bit;

    always_comb begin                                            // read ports
        pa = phys(first ? {emode != 3'd0 && !always_dn, ry} : {1'b1, ereg});
        pb = phys({d.bxa, rx});
        px = phys(q0[15:12]);
        case (d.cls)
            C_MOVE: pb = phys({r.ir[8:6] != 3'd0, rx});
            C_TWOMEM: begin pa = phys({1'b1, ry}); pb = phys({1'b1, rx}); end
            C_MOVEP: begin pa = phys({1'b1, ry}); pb = {2'b00, rx}; end
            C_DBCC: pa = {2'b00, ry};
            C_LINK, C_UNLK, C_USP: begin pa = phys({1'b1, ry}); pb = d.cls == C_USP ? P_USP : phys(4'd15); end
            C_EXG: begin pa = phys({r.ir[3], ry}); pb = phys({r.ir[7:6] == 2'd1 && r.ir[3], rx}); end
            C_PEA, C_JSR, C_BSR, C_RTS, C_RTD, C_RTR, C_RTE: pb = phys(4'd15);
            C_MUL, C_DIV: if (d.size == SZ_L) begin
                pb = {2'b00, r.ext[14:12]};
                if (first && r.st == S_EA0 && reg_op || r.st == S_EXEC) px = {2'b00, r.ext[2:0]};
            end
            C_CHK2: pb = phys(r.ext[15:12]);
            C_CAS: begin
                pb = {2'b00, r.ext[2:0]};
                if (r.st == S_CAS1) px = {2'b00, r.ext[8:6]};
            end
            C_CAS2: begin
                pb = r.st == S_C2C ? {2'b00, r.ext[18:16]} : {2'b00, r.ext[2:0]};
                px = phys(first || r.st == S_C2D ? r.ext[31:28] : r.ext[15:12]);
                pa = r.st == S_C2D ? {2'b00, r.ext[24:22]} : {2'b00, r.ext[8:6]};
            end
            C_MOVEM: begin pb = phys(mm_reg); if (r.st == S_MML) pa = phys(r.mmr); end
            C_BF: begin
                pb = r.st == S_BF4 ? {2'b00, r.ext[14:12]} : {2'b00, r.ext[8:6]};
                if (r.st == S_BF0) px = {2'b00, r.ext[2:0]};
                if (r.st == S_BF0) pa = {2'b00, ry};
            end
            C_MOVEC, C_MOVES: begin
                pb = phys(r.ext[15:12]);
                if (d.cls == C_MOVEC) pa = r.ext[2:0] == 3'd0 ? P_USP : r.ext[2:0] == 3'd3 ? P_MSP : P_ISP;
            end
            default: ;
        endcase
        if (r.st == S_X1 || r.st == S_J0) pb = phys(4'd15);
    end

    // ALU operands. ---------------------------------------------------------------------
    logic [31:0] op_e, alu_a, alu_b, res;
    size_t       alu_size, res_size;
    logic [4:0]  nccr;
    logic        cond;
    assign op_e = first ? da : r.st == S_RDW ? rdata : r.m;
    wire [31:0] quick = {28'd0, rx == 3'd0, rx};
    always_comb begin
        alu_b = d.bx ? db : op_e;
        case (d.asel)
            O_X:     alu_a = db;
            O_EXT:   alu_a = r.ext;
            O_Q:     alu_a = r.ir[15:12] == 4'h7 ? {{24{r.ir[7]}}, r.ir[7:0]} : quick;
            O_ONE:   alu_a = 32'd1;
            O_COUNT: alu_a = r.ir[5] ? db : quick;
            default: alu_a = d.asext ? {{16{op_e[15]}}, op_e[15:0]} : op_e;
        endcase
        alu_size = d.bxa ? SZ_L : d.size;
        res_size = d.op == A_PACK ? SZ_B : d.op == A_UNPK ? SZ_W : alu_size;
        case (d.cls)
            C_TWOMEM: begin alu_a = r.st == S_TM1 ? r.ext : r.m2; alu_b = r.m; end
            C_CAS:    begin alu_a = db; alu_b = r.m; end
            C_CAS2:   begin alu_a = db; alu_b = r.st == S_C2C ? r.m2 : r.m; end
            default: ;
        endcase
    end
    aluop_t alu_op;
    assign alu_op = d.cls == C_CAS2 ? A_CMP : d.op;
    m68020_alu alu (.op(alu_op), .size(alu_size), .a(alu_a), .b(alu_b), .cond, .ccr(r.ccr), .res, .nccr);

    always_comb begin
        logic c, v, z, ng;
        {ng, z, v, c} = r.ccr[3:0];
        case (r.ir[11:9])
            3'd0: cond = 1'b1;
            3'd1: cond = !c && !z;
            3'd2: cond = !c;
            3'd3: cond = !z;
            3'd4: cond = !v;
            3'd5: cond = !ng;
            3'd6: cond = ng == v;
            3'd7: cond = !z && ng == v;
        endcase
        cond = cond ^ r.ir[8];
    end

    // Multiply and divide. ----------------------------------------------------------------
    logic        md_start, md_busy, md_ovf;
    logic [31:0] md_hi, md_lo;
    wire         md_div = d.cls == C_DIV;
    wire         md_long = d.size == SZ_L;
    wire         md_signed = md_long ? r.ext[11] : r.ir[8];
    wire  [31:0] md_b = md_long ? op_e : {{16{md_signed && op_e[15]}}, op_e[15:0]};
    wire  [31:0] md_a = md_long || md_div ? db : {{16{md_signed && db[15]}}, db[15:0]};
    wire  [31:0] md_h = md_long && r.ext[10] ? dx : {32{md_signed && db[31]}};
    m68020_muldiv muldiv (.clk, .rst(cpu_rst), .ce, .start(md_start), .div(md_div), .half(!md_long), .is_signed(md_signed),
        .hi_in(md_h), .lo_in(md_a), .b(md_b), .busy(md_busy), .hi(md_hi), .lo(md_lo), .ovf(md_ovf));

    // Helpers. ------------------------------------------------------------------------------
    function automatic logic [2:0] nb(input size_t s);
        return s == SZ_B ? 3'd1 : s == SZ_W ? 3'd2 : 3'd4;
    endfunction
    function automatic logic [31:0] step(input size_t s, input logic [2:0] g);
        return s == SZ_B && g == 3'd7 ? 32'd2 : {29'd0, nb(s)};
    endfunction
    function automatic logic [31:0] sx16(input logic [15:0] v);
        return {{16{v[15]}}, v};
    endfunction
    function automatic logic [31:0] sxs(input logic [31:0] v, input size_t s);
        return s == SZ_B ? {{24{v[7]}}, v[7:0]} : s == SZ_W ? sx16(v[15:0]) : v;
    endfunction
    function automatic logic [31:0] merge(input logic [31:0] old, input logic [31:0] v, input size_t s);
        return s == SZ_B ? {old[31:8], v[7:0]} : s == SZ_W ? {old[31:16], v[15:0]} : v;
    endfunction
    wire [2:0] fc_data = {r.s, 2'b01}, fc_prog = {r.s, 2'b10};
    wire [2:0] fc_ea   = r.eapc ? fc_prog : fc_data;

    // Index register of the extension word in q0.
    wire [31:0] xval = (q0[11] ? dx : sx16(dx[15:0])) << q0[10:9];

    // MOVE's destination, if its address takes one step.
    logic        mvd_ok;
    logic [1:0]  mvd_words;
    logic [31:0] mvd_addr;
    always_comb begin
        mvd_ok = 1'b1; mvd_words = 2'd0; mvd_addr = db;
        case (r.ir[8:6])
            3'd2, 3'd3: ;
            3'd4: mvd_addr = db - step(d.size, rx);
            3'd5: begin mvd_words = 2'd1; mvd_addr = db + sx16(q0); end
            3'd7: begin
                mvd_words = r.ir[9] ? 2'd2 : 2'd1; mvd_addr = r.ir[9] ? {q0, q1} : sx16(q0);
            end
            default: mvd_ok = 1'b0;
        endcase
        if (qn < {1'b0, mvd_words}) mvd_ok = 1'b0;
    end

    // Bit fields. The field is worked on at the top of a long word.
    wire [31:0] bf_mask = ~(32'hFFFF_FFFF >> r.bfw);
    wire        bf_dn   = r.ir[5:3] == 3'd0;
    wire [2:0]  bf_bo   = r.bfo[2:0];
    wire [5:0]  bf_bits = {3'd0, bf_bo} + r.bfw;                 // from the first byte's top
    wire [2:0]  bf_n    = 3'((bf_bits + 6'd7) >> 3);             // bytes, 1 to 5
    wire [31:0] bf_ins  = db << (6'd32 - r.bfw);
    logic [5:0] bf_lz;
    always_comb begin
        bf_lz = r.bfw;
        for (int i = 0; i < 32; i++) if (r.m2[i] && 6'(31 - i) < r.bfw) bf_lz = 6'(31 - i);
    end
    logic [31:0] bf_new;
    always_comb
        case (r.ir[10:8])
            3'd2:    bf_new = r.m2 ^ bf_mask;
            3'd4:    bf_new = r.m2 & ~bf_mask;
            3'd6:    bf_new = r.m2 | bf_mask;
            default: bf_new = (r.m2 & ~bf_mask) | (bf_ins & bf_mask);
        endcase
    wire [39:0] bf_put_m = {bf_mask, 8'd0} >> bf_bo;
    wire [39:0] bf_put   = (r.bf & ~bf_put_m) | (({bf_new, 8'd0} >> bf_bo) & bf_put_m);

    // The sequencer. --------------------------------------------------------------------------
    logic ex, stall, starved;
    logic [31:0] bd, t;
    logic [15:0] srv;

    // Register write; save remembers an old value in case of a bus error, and w_an does both.
    function automatic void w_reg(input logic [3:0] g, input logic [31:0] v);
        rfwe = 1'b1; rfwa = phys(g); rfwd = v;
    endfunction
    function automatic void save(input logic [3:0] g, input logic [31:0] old);
        if (r.je[0]) begin n.je[1] = 1'b1; n.jr1 = g; n.jd1 = old; end
        else begin n.je[0] = 1'b1; n.jr0 = g; n.jd0 = old; end
    endfunction
    function automatic void w_an(input logic [2:0] g, input logic [31:0] v, input logic [31:0] old);
        w_reg({1'b1, g}, v);
        save({1'b1, g}, old);
    endfunction
    function automatic void rd(input logic [31:0] a, input logic [2:0] cnt, input logic [2:0] f, input state_t ret);
        breq = 1'b1; bwe = 1'b0; baddr = a; bn = cnt; bfc = f;
        n.rqa = a; n.rqn = cnt; n.rqfc = f; n.ret = ret;
        n.st = avail ? S_RDW : S_RDI;
    endfunction
    function automatic void wr(input logic [31:0] a, input logic [2:0] cnt, input logic [31:0] v, input logic [2:0] f,
                               input state_t ret);
        // The write that ends an instruction starts when its clocks are used up.
        breq = ret != S_FIN || n.budget <= 0;
        bwe = 1'b1; baddr = a; bn = cnt; bfc = f; bdata = v;
        n.rqa = a; n.rqn = cnt; n.rqfc = f; n.rqd = v; n.ret = ret;
        n.st = avail && breq ? ret : S_WRI;
    endfunction
    function automatic void exc(input logic [7:0] v, input logic [3:0] f, input logic [31:0] pc);
        n.vec = v; n.fmt = f; n.xpc = pc; n.st = S_X0; n.intr = 1'b0;
    endfunction
    // Bus and address errors.
    function automatic void fault(input logic [7:0] v, input logic [15:0] w, input logic [31:0] a, input logic [31:0] pc);
        exc(v, 4'hB, pc);
        n.ssw = w; n.fa = a; n.g0 = 1'b1; n.trace = 1'b0; n.lock = 1'b0;
        n.st = r.g0 ? S_HALT : S_J1;
    endfunction
    function automatic void jump(input logic [31:0] a);
        n.flow = 1'b1;
        if (a[0]) begin breq = 1'b0; rfwe = 1'b0; fault(8'd3, 16'h5000 | {13'd0, n.s, 2'b10}, a, a); end
        else begin flush = 1'b1; flush_pc = a; end
    endfunction
    function automatic void set_sr(input logic [15:0] v);
        {n.t1, n.t0, n.s, n.ms} = v[15:12]; n.im = v[10:8]; n.ccr = v[4:0];
    endfunction
    function automatic void ea_final(input logic [31:0] a);
        n.ea = a;
        if (r.e2) wr(a, nb(d.size), r.m, fc_data, S_FIN);
        else if (d.eam == E_ADDR) n.st = S_EXEC;
        else rd(a, nb(d.size), n.eapc ? fc_prog : fc_data, S_EXEC);
    endfunction
    // Clocks of the address, from the tables for fetching and calculating one.
    function automatic void cost(input logic [8:0] fea, input logic [8:0] calc, input logic [8:0] jmp);
        n.budget = n.budget + (d.cls == C_JMP || d.cls == C_JSR ? jmp : d.cea ? calc : fea);
    endfunction

    always_comb begin
        n = r;
        {rfwe, rfwa, rfwd} = '0;
        {breq, bwe, baddr, bn, bfc, bdata, biack} = '0;
        block = r.lock; wr_clear = 1'b0; nmi_ack = 1'b0;
        tk = 2'd0; flush = 1'b0; flush_pc = r.ea; cclear = 1'b0; centry = 1'b0;
        md_start = 1'b0; ex = 1'b0; stall = 1'b0; starved = 1'b0; bd = '0; t = '0; srv = '0;
        n.budget = r.budget == -9'sd256 ? r.budget : r.budget - 9'sd1;  // a long wait, as in STOP, must not wrap it

        case (r.st)
        S_START, S_EA0:
            if (r.st == S_START && d.priv && !r.s) begin n.trace = 1'b0; exc(8'd8, 4'd0, r.ipc); end
            else if (r.st == S_START && d.pre != P_NONE) begin
                if (qn >= {1'b0, d.pre}) begin
                    n.ext = d.pre == P_LONG ? {q0, q1} : sx16(q0); tk = d.pre; n.st = S_EA0;
                    if (d.cls == C_ALU && d.asel == O_EXT && !(d.op inside {A_BTST, A_BCHG, A_BCLR, A_BSET, A_PACK, A_UNPK}))
                        n.budget = n.budget + (d.pre == P_LONG ? 9'sd4 : 9'sd2);
                end else starved = 1'b1;
            end else if (d.eam == E_NONE || reg_op || (d.cls == C_MOVEM && (mm_pre || mm_post))) begin
                ex = 1'b1;
                if (d.cls == C_MOVEM) n.budget = n.budget + 9'sd2;
            end else
                case (r.ir[5:3])
                    3'd2, 3'd3: begin
                        cost(9'd4, 9'd2, 9'd2);
                        ea_final(da);
                        if (r.ir[3]) w_an(ry, da + step(d.size, ry), da);
                    end
                    3'd4, 3'd5: begin cost(9'd5, 9'd2, 9'd4); n.st = S_EA1; end
                    3'd6: n.st = S_EAX;
                    default:
                        case (ry)
                            3'd0:
                                if (qn != 0) begin cost(9'd4, 9'd2, 9'd2); tk = 2'd1; ea_final(sx16(q0)); end
                                else starved = 1'b1;
                            3'd1:
                                if (qn >= 3'd2) begin cost(9'd4, 9'd4, 9'd2); tk = 2'd2; ea_final({q0, q1}); end
                                else starved = 1'b1;
                            3'd2: begin cost(9'd5, 9'd2, 9'd4); n.eapc = 1'b1; n.st = S_EA1; end
                            3'd3: begin n.eapc = 1'b1; n.st = S_EAX; end
                            default:                              // immediate
                                if (qn >= (d.size == SZ_L ? 3'd2 : 3'd1)) begin
                                    cost(d.size == SZ_L ? 9'd4 : 9'd2, 9'd2, 9'd2);
                                    tk = d.size == SZ_L ? 2'd2 : 2'd1;
                                    n.m = d.size == SZ_L ? {q0, q1} : {16'd0, q0};
                                    n.st = S_EXEC;
                                end else starved = 1'b1;
                        endcase
                endcase
        S_EA1:                                                    // -(An), (d16,An), (d16,PC)
            if (r.ir[5:3] == 3'd4) begin
                t = da - step(d.size, ry);
                ea_final(t); w_an(ry, t, da);
            end else if (qn != 0) begin
                tk = 2'd1; ea_final((r.eapc ? pcq : da) + sx16(q0));
            end else starved = 1'b1;
        S_EAX:                                                    // extension word with an index
            if (qn != 0) begin
                tk = 2'd1; n.index = q0[15:12];
                bd = r.eapc ? pcq : da;
                if (!q0[8]) begin
                    if (r.e2) n.budget = n.budget + 9'sd2; else cost(9'd7, 9'd4, 9'd6);
                    ea_final(bd + xval + {{24{q0[7]}}, q0[7:0]});
                end else begin
                    logic [8:0] c;
                    if (q0[2:0] == 0) c = q0[5:4] == 2'd3 ? 9'd13 : q0[5:4] == 2'd2 && (q0[7] || q0[6]) ? 9'd9 : 9'd7;
                    else c = (q0[5:4] == 2'd3 ? 9'd18 : q0[5:4] == 2'd2 ? 9'd14 : 9'd12) + (q0[1] ? 9'd2 : 9'd0);
                    if (r.e2) n.budget = n.budget + c - 9'd3; else cost(c, c - 9'd1, c - 9'd1);
                    n.fx = q0; n.xi = q0[6] ? '0 : xval; n.ea = q0[7] ? '0 : bd; n.st = S_EABD;
                end
            end else starved = 1'b1;
        S_EABD:
            if (qn >= (r.fx[5:4] == 2'd3 ? 3'd2 : r.fx[5:4] == 2'd2 ? 3'd1 : 3'd0)) begin
                bd = r.fx[5:4] == 2'd3 ? {q0, q1} : r.fx[5:4] == 2'd2 ? sx16(q0) : '0;
                tk = r.fx[5] ? {1'b0, 1'b1} + {1'b0, r.fx[4]} : 2'd0;
                t = r.ea + bd + (r.fx[2] ? '0 : r.xi);
                if (r.fx[2:0] == 3'd0) ea_final(t);
                else rd(t, 3'd4, fc_ea, S_EAOD);
            end else starved = 1'b1;
        S_EAOD:
            if (qn >= (r.fx[1:0] == 2'd3 ? 3'd2 : r.fx[1:0] == 2'd2 ? 3'd1 : 3'd0)) begin
                bd = r.fx[1:0] == 2'd3 ? {q0, q1} : r.fx[1:0] == 2'd2 ? sx16(q0) : '0;
                tk = r.fx[1] ? {1'b0, 1'b1} + {1'b0, r.fx[0]} : 2'd0;
                n.st = S_EXEC;
                if (r.e2) begin                                   // r.m was the pointer, r.m2 is the data
                    n.m = r.m2; n.ea = r.m + bd + (r.fx[2] ? r.xi : '0);
                    wr(n.ea, nb(d.size), r.m2, fc_data, S_FIN);
                end else ea_final(r.m + bd + (r.fx[2] ? r.xi : '0));
            end else starved = 1'b1;
        S_EXEC: ex = 1'b1;

        // Bus cycles that had to wait, and the end of a read.
        S_RDI: begin stall = 1'b1; rd(r.rqa, r.rqn, r.rqfc, r.ret); biack = r.ret == S_INT; end
        S_WRI: begin stall = r.budget <= 1; wr(r.rqa, r.rqn, r.rqd, r.rqfc, r.ret); end
        S_RDW: begin
            stall = bextra || d.cls == C_MOVEM;
            // MOVE from memory works out a simple destination during the read.
            if (d.cls == C_MOVE && r.ret == S_EXEC && !r.e2 && r.ir[8:7] != 2'd0 && !r.e2_done && mvd_ok &&
                !(bdone && berr)) begin
                n.e2_done = 1'b1; n.ea = mvd_addr; tk = mvd_words;
                if (r.ir[8:6] == 3'd3) w_an(rx, db + step(d.size, rx), db);
                if (r.ir[8:6] == 3'd4) w_an(rx, mvd_addr, db);
            end
            if (bdone) begin
                n.m = rdata; n.st = r.ret;
                if (berr) begin
                    if (d.cls == C_BKPT && r.ret == S_BKPT) exc(8'd4, 4'd0, r.ipc);
                    else if (r.ret == S_INT) begin n.vec = 8'd24; n.st = S_X0; end          // spurious
                    else fault(8'd2, {8'h01, r.lock, 1'b1, now_left[1:0], 1'b0, r.rqfc}, now_addr, r.ipc);
                end else if (r.ret == S_TM1 && d.op == A_CMP) begin
                    // CMPM reads its second operand without a pause.
                    n.m2 = rdata; w_an(rx, db + step(d.size, rx), db); rd(db, nb(d.size), fc_data, S_TM2);
                end else if (n.e2_done && r.ret == S_EXEC) begin
                    n.ccr = nccr; wr(n.ea, nb(d.size), rdata, fc_data, S_FIN);
                end
            end
        end

        S_MVD:                                                    // MOVE's destination address
            if (r.ir[8:6] == 3'd6) begin n.e2 = 1'b1; n.m2 = r.m; n.eapc = 1'b0; n.st = S_EAX; end
            else if (mvd_ok) begin
                tk = mvd_words; wr(mvd_addr, nb(d.size), r.m, fc_data, S_FIN);
                if (r.ir[8:6] == 3'd4) w_an(rx, mvd_addr, db);
            end else starved = 1'b1;

        S_TM1:                                                    // second address of a memory pair
            if (d.op == A_PACK || d.op == A_UNPK) begin
                t = db - step(res_size, rx); w_an(rx, t, db); wr(t, nb(res_size), res, fc_data, S_FIN);
            end else begin
                t = db - step(d.size, rx); w_an(rx, t, db);
                n.m2 = r.m; n.ea = t; rd(t, nb(d.size), fc_data, S_TM2);
            end
        S_TM2: begin
            n.ccr = nccr;
            if (d.op == A_CMP) n.st = S_FIN; else wr(r.ea, nb(d.size), res, fc_data, S_FIN);
        end

        S_MD:
            if (!md_busy) begin
                logic ov;
                n.st = S_FIN;
                if (md_div) begin
                    ov = md_ovf || (!md_long && (md_signed ? md_lo != sx16(md_lo[15:0]) : md_lo[31:16] != 0));
                    n.ccr[1:0] = {ov, 1'b0};
                    if (!ov) begin
                        n.ccr[3:2] = md_long ? {md_lo[31], md_lo == 0} : {md_lo[15], md_lo[15:0] == 0};
                        if (!md_long) w_reg({1'b0, rx}, {md_hi[15:0], md_lo[15:0]});
                        else begin
                            w_reg({1'b0, r.ext[2:0]}, md_hi);
                            n.pw = 1'b1; n.pwr = {1'b0, r.ext[14:12]}; n.pwd = md_lo;
                        end
                    end
                end else begin
                    n.ccr[3:0] = {md_lo[31], md_lo == 0, 2'b00};
                    if (!md_long) w_reg({1'b0, rx}, md_lo);
                    else begin
                        w_reg({1'b0, r.ext[14:12]}, md_lo);
                        if (r.ext[10]) begin
                            n.pw = 1'b1; n.pwr = {1'b0, r.ext[2:0]}; n.pwd = md_hi;
                            n.ccr[3:2] = {md_hi[31], {md_hi, md_lo} == 0};
                        end else n.ccr[1] = md_hi != (md_signed ? {32{md_lo[31]}} : 32'd0);
                    end
                end
            end

        S_MML: begin                                              // MOVEM to registers
            stall = 1'b1;
            // A bus error starts the instruction again, so the old address and index are kept.
            if (r.mmv) begin
                w_reg(r.mmr, d.size == SZ_W ? sx16(r.m[15:0]) : r.m);
                if (r.mmr == {1'b1, ry} || (r.ir[5:3] == 3'd6 || r.ir[5:0] == 6'h3B) && r.mmr == r.index) save(r.mmr, da);
            end
            n.mmv = 1'b0;
            if (r.mask == 0) n.st = S_MME;
            else begin
                rd(r.ea, nb(d.size), fc_ea, S_MML);
                n.mmv = 1'b1; n.mmr = mm_reg; n.mask = r.mask & (r.mask - 16'd1); n.ea = r.ea + {29'd0, nb(d.size)};
            end
        end
        S_MMS: begin                                              // MOVEM to memory
            stall = r.budget <= 1;
            if (!stall) ;                                         // the first write waits for its clock
            else if (r.mask == 0) n.st = S_MME;
            else begin
                t = mm_pre ? r.ea - {29'd0, nb(d.size)} : r.ea;
                wr(t, nb(d.size), mm_pre && mm_reg == {1'b1, ry} ? db - {29'd0, nb(d.size)} : db, fc_data, S_MMS);
                n.ea = mm_pre ? t : r.ea + {29'd0, nb(d.size)}; n.mask = r.mask & (r.mask - 16'd1);
            end
        end
        S_MME: begin if (mm_pre || mm_post) w_reg({1'b1, ry}, r.ea); n.st = S_FIN; end

        S_MPR: begin                                              // MOVEP, reading
            n.m2 = {r.m2[23:0], r.m[7:0]};
            if (r.cnt[1:0] == 0) begin
                w_reg({1'b0, rx}, d.size == SZ_L ? n.m2 : {db[31:16], n.m2[15:0]}); n.st = S_FIN;
            end else begin
                rd(r.ea, 3'd1, fc_data, S_MPR); n.ea = r.ea + 32'd2; n.cnt = r.cnt - 10'd1;
            end
        end
        S_MPW: begin
            wr(r.ea, 3'd1, db >> {r.cnt[1:0], 3'b000}, fc_data, r.cnt[1:0] == 0 ? S_FIN : S_MPW);
            n.ea = r.ea + 32'd2; n.cnt = r.cnt - 10'd1;
        end

        S_RTR: begin n.ccr = r.m[4:0]; n.cnt = 10'd6; rd(db + 32'd2, 3'd4, fc_data, S_RTS); end
        S_RTS: begin
            w_reg(4'd15, db + {22'd0, r.cnt} + (d.cls == C_RTD ? r.ext : 32'd0)); n.st = S_FIN; jump(r.m);
        end
        S_LINK: begin w_reg(4'd15, r.m2); n.st = S_FIN; end
        S_UNLK: begin w_reg({1'b1, ry}, r.m); n.st = S_FIN; end

        S_CK1: begin n.m2 = r.m; rd(r.ea + {29'd0, nb(d.size)}, nb(d.size), fc_ea, S_CK2); end
        S_CK2: begin                                              // CMP2, CHK2: m2 to m
            logic [31:0] lo, hi, v;
            size_t cs;
            cs = r.ext[15] ? SZ_L : d.size;
            lo = r.ext[15] ? sxs(r.m2, d.size) : r.m2; hi = r.ext[15] ? sxs(r.m, d.size) : r.m;
            v = merge('0, db - lo, cs); t = merge('0, hi - lo, cs);
            n.ccr[2] = v == 0 || v == t; n.ccr[0] = v > t;
            n.st = S_FIN;
            if (n.ccr[0] && r.ext[11]) exc(8'd6, 4'd2, pcq);
        end

        S_CAS1: begin
            n.ccr = {r.ccr[4], nccr[3:0]};
            if (nccr[2]) wr(r.ea, nb(d.size), dx, fc_data, S_FIN);
            else begin w_reg({1'b0, r.ext[2:0]}, merge(db, r.m, d.size)); n.st = S_FIN; end
        end
        // CAS2: m2 and m are the two operands. Both compares must hold.
        S_C2A: begin n.m2 = r.m; rd(dx, nb(d.size), fc_data, S_C2C); end
        S_C2C: begin
            n.ccr = {r.ccr[4], nccr[3:0]}; n.st = S_C2B;
            if (!nccr[2]) begin
                w_reg({1'b0, r.ext[18:16]}, merge(db, r.m2, d.size)); n.cnt = 10'd1; n.st = S_C2W;
            end
        end
        S_C2B: begin
            n.ccr = {r.ccr[4], nccr[3:0]}; n.st = S_C2D;
            if (!nccr[2]) begin n.cnt = 10'd1; n.st = S_C2W; end
        end
        S_C2D: wr(dx, nb(d.size), da, fc_data, S_C2W);
        S_C2W:
            if (r.cnt[0]) begin w_reg({1'b0, r.ext[2:0]}, merge(db, r.m, d.size)); n.st = S_FIN; end
            else wr(dx, nb(d.size), da, fc_data, S_FIN);

        S_TAS1: begin n.ccr = nccr; wr(r.ea, 3'd1, res, fc_data, S_FIN); end

        S_BF0: begin                                              // offset, width and place
            n.bfw = r.ext[5] ? {dx[4:0] == 0, dx[4:0]} : {r.ext[4:0] == 0, r.ext[4:0]};
            n.bfo = r.ext[11] ? db : {27'd0, r.ext[10:6]};
            if (bf_dn) begin
                n.bf[39:8] = da; n.m2 = (da << n.bfo[4:0]) | (da >> (6'd32 - {1'b0, n.bfo[4:0]})); n.st = S_BF4;
            end else begin n.ea = r.ea + {{3{n.bfo[31]}}, n.bfo[31:3]}; n.st = S_BF1; end
        end
        S_BF1: begin
            rd(r.ea, bf_n > 3'd4 ? 3'd4 : bf_n, fc_ea, S_BF2);
            if (bf_n == 3'd5)                                     // a fifth byte takes longer
                case (r.ir[10:8])
                    3'd0:       n.budget = n.budget + 9'sd4;
                    3'd1, 3'd3: n.budget = n.budget + 9'sd5;
                    3'd7:       n.budget = n.budget + 9'sd6;
                    default:    n.budget = n.budget + 9'sd8;
                endcase
        end
        S_BF2: begin
            if (r.cnt[0]) n.bf[7:0] = r.m[7:0];
            else n.bf = {r.m, 8'd0} << {3'd4 - (bf_n > 3'd4 ? 3'd4 : bf_n), 3'b000};
            n.cnt = 10'd1; n.m2 = 32'((n.bf << bf_bo) >> 8);
            if (bf_n == 3'd5 && !r.cnt[0]) rd(r.ea + 32'd4, 3'd1, fc_ea, S_BF2);
            else n.st = S_BF4;
        end
        S_BF4: begin
            n.st = S_FIN; n.ccr[3:0] = {r.m2[31], (r.m2 & bf_mask) == 0, 2'b00};
            case (r.ir[10:8])
                3'd0: ;
                3'd1: w_reg({1'b0, r.ext[14:12]}, r.m2 >> (6'd32 - r.bfw));
                3'd3: w_reg({1'b0, r.ext[14:12]}, 32'($signed(r.m2) >>> (6'd32 - r.bfw)));
                3'd5: w_reg({1'b0, r.ext[14:12]}, r.bfo + {26'd0, bf_lz});
                default: begin
                    if (r.ir[10:8] == 3'd7) n.ccr[3:2] = {bf_ins[31], (bf_ins & bf_mask) == 0};
                    n.m = bf_new; n.bf = bf_put; n.st = S_BF5;
                end
            endcase
        end
        S_BF5:
            if (bf_dn) begin
                w_reg({1'b0, ry}, (r.m >> r.bfo[4:0]) | (r.m << (6'd32 - {1'b0, r.bfo[4:0]}))); n.st = S_FIN;
            end else
                wr(r.ea, bf_n > 3'd4 ? 3'd4 : bf_n, r.bf[39:8] >> {3'd4 - (bf_n > 3'd4 ? 3'd4 : bf_n), 3'b000},
                   fc_data, bf_n == 3'd5 ? S_BF6 : S_FIN);
        S_BF6: wr(r.ea + 32'd4, 3'd1, {24'd0, r.bf[7:0]}, fc_data, S_FIN);

        S_MVS: begin
            w_reg(r.ext[15:12], r.ext[15] ? sxs(r.m, d.size) : merge(db, r.m, d.size)); n.st = S_FIN;
        end

        S_STOP: if (r.trace || int_due) n.st = S_FIN;
        S_RSTI: begin n.cnt = r.cnt - 10'd1; if (r.cnt == 0) n.st = S_FIN; end
        S_BKPT: begin n.ir = r.m[15:0]; n.d = dec; n.budget = {2'b00, dec.t}; n.st = S_START; end

        // RTE. ------------------------------------------------------------------------------
        S_RTE0: rd(db, 3'd2, fc_data, S_RTE1);
        S_RTE1: begin n.m2 = r.m; rd(db + 32'd6, 3'd2, fc_data, S_RTE2); end
        S_RTE2: begin
            n.fmt = r.m[15:12];
            case (r.m[15:12])
                4'h1: begin w_reg(4'd15, db + 32'd8); set_sr(r.m2[15:0]); n.st = S_RTE0; end
                4'h0, 4'h2, 4'h9: rd(db + 32'd2, 3'd4, fc_data, S_RTE3);
                4'hA, 4'hB: rd(db + 32'd10, 3'd2, fc_data, S_RTB0);
                default: begin n.trace = 1'b0; exc(8'd14, 4'd0, r.ipc); end
            endcase
        end
        S_RTE3: begin
            w_reg(4'd15, db + (r.fmt == 4'h0 ? 32'd8 : r.fmt == 4'h2 ? 32'd12 : r.fmt == 4'h9 ? 32'd20 :
                               r.fmt == 4'hA ? 32'd32 : 32'd92));
            set_sr(r.m2[15:0]); n.st = S_FIN; jump(r.m);
        end
        S_RTB0: begin                                             // write again what a bus error stopped
            n.ssw = r.m[15:0];
            if (r.m[8] && !r.m[6]) rd(db + 32'd16, 3'd4, fc_data, S_RTB1);
            else rd(db + 32'd2, 3'd4, fc_data, S_RTE3);
        end
        S_RTB1: begin n.ea = r.m; rd(db + 32'd24, 3'd4, fc_data, S_RTB2); end
        S_RTB2: wr(r.ea, {r.ssw[5:4] == 0, r.ssw[5:4]}, r.m, r.ssw[2:0], S_RTB3);
        S_RTB3: rd(db + 32'd2, 3'd4, fc_data, S_RTE3);

        // Exceptions. ---------------------------------------------------------------------------
        S_J1: begin                                               // undo changed registers
            if (r.je[1]) w_reg(r.jr1, r.jd1);
            n.je[1] = 1'b0; n.st = S_J0;
        end
        S_J0: begin
            if (r.je[0]) w_reg(r.jr0, r.jd0);
            n.je[0] = 1'b0; n.st = S_X0;
        end
        S_INT: begin n.vec = autovec ? {5'd3, r.lvl} : r.m[7:0]; n.st = S_X0; end
        S_X0: begin
            n.srs = sr; {n.t1, n.t0} = 2'b00; n.s = 1'b1; n.st = S_X1;
            if (r.intr) n.im = r.lvl;
        end
        S_X1: begin
            n.ea = db - (r.fmt == 4'hB ? 32'd92 : r.fmt == 4'h2 ? 32'd12 : 32'd8);
            w_reg(4'd15, n.ea); n.cnt = '0; n.st = S_X2;
        end
        S_X2: begin
            n.cnt = r.cnt + 10'd1;
            case (r.cnt[5:0])
                6'd0: wr(r.ea + 32'd6, 3'd2, {16'd0, r.fmt, 2'b00, r.vec, 2'b00}, fc_data, S_X2);
                6'd1: wr(r.ea + 32'd2, 3'd4, r.xpc, fc_data, S_X2);
                6'd2: wr(r.ea, 3'd2, {16'd0, r.srs}, fc_data, r.fmt[1] ? S_X2 : S_X3);
                default: begin
                    if (r.fmt == 4'h2) t = r.ipc;
                    else
                        case (r.cnt[5:0])
                            6'd3:    t = {16'd0, r.ssw};
                            6'd5:    t = r.fa;
                            6'd7:    t = r.fd;
                            6'd10:   t = r.xpc + 32'd4;           // stage B address
                            default: t = '0;
                        endcase
                    wr(r.ea + {24'd0, r.cnt[5:0], 2'b00} - 32'd4, 3'd4, t, fc_data,
                       r.fmt == 4'h2 || r.cnt[5:0] == 6'd23 ? S_X3 : S_X2);
                end
            endcase
        end
        S_X3:
            if (r.intr && r.ms) begin                             // throwaway frame on the interrupt stack
                n.srs = sr; n.ms = 1'b0; n.fmt = 4'h1; n.st = S_X1;
            end else n.st = S_X4;
        S_X4: rd(r.vbr + {22'd0, r.vec, 2'b00}, 3'd4, fc_data, S_X5);
        S_X5: begin n.intr = 1'b0; n.st = S_FIN; jump(r.m); n.flow = 1'b0; end
        S_RES0: rd(32'd0, 3'd4, 3'd6, S_RES1);
        S_RES1: begin w_reg(4'd15, r.m); rd(32'd4, 3'd4, 3'd6, S_X5); end
        S_HALT: ;

        S_FIN: begin
            n.lock = 1'b0; block = 1'b0;
            if (r.pw) w_reg(r.pwr, r.pwd);
            n.pw = 1'b0;
            if (wr_fault) begin
                wr_clear = 1'b1; n.fd = f_data;
                fault(8'd2, {8'h01, 1'b0, 1'b0, f_left[1:0], 1'b0, f_fc}, f_addr, pcq);
                n.je = 2'b00;
            end else if (r.budget <= 1) begin
                n.g0 = 1'b0;
                if (r.trace || (r.flow && r.trace_flow)) begin {n.trace, n.flow} = '0; exc(8'd9, 4'd2, pcq); end
                else if (int_due) begin
                    exc(8'd0, 4'd0, pcq); n.lvl = level; nmi_ack = level == 3'd7; n.intr = 1'b1;
                    rd({28'hFFF_FFFF, level, 1'b1}, 3'd1, 3'd7, S_INT); biack = 1'b1;
                end else if (qn != 0) begin
                    n.ir = q0; n.d = dec; n.ipc = pcq; tk = 2'd1; n.st = S_START; n.budget = {2'b00, dec.t};
                    n.trace = r.t1; n.trace_flow = r.t0; n.flow = 1'b0; n.je = 2'b00;
                    {n.eapc, n.e2, n.e2_done, n.mmv} = '0; n.cnt = '0;
                end
            end
        end
        default: n.st = S_HALT;
        endcase

        // Execution. --------------------------------------------------------------------------------
        if (ex) begin
            n.st = S_FIN;
            case (d.cls)
            C_ALU: begin
                n.ccr = nccr;
                case (d.dst)
                    D_X:  w_reg({1'b0, rx}, merge(db, res, res_size));
                    D_XA: w_reg({1'b1, rx}, res);
                    D_E:
                        if (reg_op) w_reg(e_name, merge(da, res, res_size));
                        else wr(r.ea, nb(d.size), res, fc_data, S_FIN);
                    default: ;
                endcase
            end
            C_MOVE: begin
                n.m = op_e;
                if (r.ir[8:6] == 3'd1) w_reg({1'b1, rx}, sxs(op_e, d.size));
                else begin
                    n.ccr = nccr;
                    if (r.ir[8:6] == 3'd0) w_reg({1'b0, rx}, merge(db, op_e, d.size));
                    else if (r.ir[8:7] == 2'd1) begin
                        wr(db, nb(d.size), op_e, fc_data, S_FIN);
                        if (r.ir[6]) w_an(rx, db + step(d.size, rx), db);
                    end else n.st = S_MVD;
                end
            end
            C_TWOMEM: begin
                t = d.op == A_CMP ? da : da - step(d.size, ry);
                w_an(ry, d.op == A_CMP ? da + step(d.size, ry) : t, da);
                rd(t, nb(d.size), fc_data, S_TM1);
            end
            C_MUL, C_DIV:
                if (md_div && md_b == 0) exc(8'd5, 4'd2, pcq);
                else begin
                    md_start = 1'b1; n.st = S_MD;
                    if (md_div && md_long && md_signed) n.budget = n.budget + 9'sd12;
                end
            C_MOVEM: begin
                n.mask = r.ext[15:0]; n.ea = mm_pre || mm_post ? da : r.ea;
                n.st = r.ir[10] ? S_MML : S_MMS;
            end
            C_MOVEP: begin
                t = da + r.ext; n.ea = t; n.cnt = d.size == SZ_L ? 10'd3 : 10'd1; n.m2 = '0;
                if (r.ir[7]) n.st = S_MPW;
                else begin rd(t, 3'd1, fc_data, S_MPR); n.ea = t + 32'd2; end
            end
            C_LEA: w_reg({1'b1, rx}, r.ea);
            C_PEA: begin wr(db - 32'd4, 3'd4, r.ea, fc_data, S_FIN); w_reg(4'd15, db - 32'd4); end
            C_JMP: jump(r.ea);
            C_JSR: begin
                wr(db - 32'd4, 3'd4, pcq, fc_data, S_FIN); w_reg(4'd15, db - 32'd4); jump(r.ea);
            end
            C_BCC, C_BSR:
                if (qn < (r.ir[7:0] == 8'h00 ? 3'd1 : r.ir[7:0] == 8'hFF ? 3'd2 : 3'd0)) begin
                    starved = 1'b1; n.st = r.st;
                end else begin
                    tk = r.ir[7:0] == 8'h00 ? 2'd1 : r.ir[7:0] == 8'hFF ? 2'd2 : 2'd0;
                    t = pcq + (r.ir[7:0] == 8'h00 ? sx16(q0) : r.ir[7:0] == 8'hFF ? {q0, q1} : {{24{r.ir[7]}}, r.ir[7:0]});
                    if (d.cls == C_BSR) begin
                        wr(db - 32'd4, 3'd4, pcq + {29'd0, tk, 1'b0}, fc_data, S_FIN); w_reg(4'd15, db - 32'd4); jump(t);
                    end else if (cond) jump(t);
                    else if (r.ir[7:0] != 8'h00 && r.ir[7:0] != 8'hFF) n.budget = n.budget - 9'sd2;
                end
            C_DBCC:
                if (qn == 0) begin starved = 1'b1; n.st = r.st; end
                else begin
                    tk = 2'd1;
                    if (!cond) begin
                        w_reg({1'b0, ry}, {da[31:16], da[15:0] - 16'd1});
                        if (da[15:0] != 0) jump(pcq + sx16(q0)); else n.budget = n.budget + 9'sd4;
                    end
                end
            C_RTS, C_RTD: begin n.cnt = 10'd4; rd(db, 3'd4, fc_data, S_RTS); end
            C_RTR: rd(db, 3'd2, fc_data, S_RTR);
            C_RTE: n.st = S_RTE0;
            C_LINK: begin
                t = db - 32'd4; n.m2 = t + r.ext;
                wr(t, 3'd4, ry == 3'd7 ? t : da, fc_data, S_LINK);
                w_reg({1'b1, ry}, t);
            end
            C_UNLK: begin rd(da, 3'd4, fc_data, S_UNLK); w_an(3'd7, da + 32'd4, db); end
            C_EXG: begin
                w_reg({r.ir[7:6] == 2'd1 && r.ir[3], rx}, da);
                n.pw = 1'b1; n.pwr = {r.ir[3], ry}; n.pwd = db;
            end
            C_TRAP: exc(d.vec, 4'd0, pcq);
            C_TRAPCC: if (r.ir[15:12] == 4'h4 ? r.ccr[1] : cond) exc(8'd7, 4'd2, pcq);
            C_CHK: begin
                logic neg, high;
                neg = d.size == SZ_W ? db[15] : db[31];
                high = $signed(sxs(db, d.size)) > $signed(sxs(op_e, d.size));
                n.ccr[2:0] = 3'b000;
                if (neg || high) begin n.ccr[3] = neg; exc(8'd6, 4'd2, pcq); end
            end
            C_CHK2: rd(r.ea, nb(d.size), fc_ea, S_CK1);
            C_CAS: begin n.lock = 1'b1; block = 1'b1; rd(r.ea, nb(d.size), fc_data, S_CAS1); end
            C_CAS2: begin n.lock = 1'b1; block = 1'b1; rd(dx, nb(d.size), fc_data, S_C2A); end
            C_TAS: begin n.lock = 1'b1; block = 1'b1; rd(r.ea, 3'd1, fc_data, S_TAS1); end
            C_BF: n.st = S_BF0;
            C_MOVEC:
                case (r.ext[11:0])
                    12'h000, 12'h001, 12'h002, 12'h801, 12'h802: begin
                        if (!r.ir[0])
                            w_reg(r.ext[15:12], r.ext[11:0] == 12'h000 ? {29'd0, r.sfc} : r.ext[11:0] == 12'h001 ? {29'd0, r.dfc} :
                                  r.ext[11:0] == 12'h002 ? {30'd0, r.cacr} : r.ext[11:0] == 12'h801 ? r.vbr : r.caar);
                        else
                            case (r.ext[11:0])
                                12'h000: n.sfc = db[2:0];
                                12'h001: n.dfc = db[2:0];
                                12'h002: begin n.cacr = db[1:0]; centry = db[2]; cclear = db[3]; end
                                12'h801: n.vbr = db;
                                default: n.caar = db;
                            endcase
                    end
                    12'h800, 12'h803, 12'h804:
                        if (!r.ir[0]) w_reg(r.ext[15:12], da);
                        else begin rfwe = 1'b1; rfwa = pa; rfwd = db; end
                    default: begin n.trace = 1'b0; exc(8'd4, 4'd0, r.ipc); end
                endcase
            C_MOVES:
                if (r.ext[11]) wr(r.ea, nb(d.size), db, r.dfc, S_FIN);
                else rd(r.ea, nb(d.size), r.sfc, S_MVS);
            C_TOSR: begin
                srv = r.ir[15:12] != 4'h0 ? op_e[15:0] : r.ir[11:9] == 3'd0 ? sr | r.ext[15:0] :
                      r.ir[11:9] == 3'd1 ? sr & r.ext[15:0] : sr ^ r.ext[15:0];
                if (d.priv) begin set_sr(srv); jump(pcq); end
                else n.ccr = srv[4:0];
            end
            C_FROMSR: begin
                srv = r.ir[9] ? {11'd0, r.ccr} : sr;
                if (reg_op) w_reg({1'b0, ry}, {da[31:16], srv});
                else wr(r.ea, 3'd2, {16'd0, srv}, fc_data, S_FIN);
            end
            C_USP: if (r.ir[3]) w_reg({1'b1, ry}, db); else begin rfwe = 1'b1; rfwa = P_USP; rfwd = da; end
            C_STOP: begin set_sr(r.ext[15:0]); n.st = S_STOP; end
            C_RESET: begin n.cnt = 10'd511; n.st = S_RSTI; end
            C_NOP: if (writing) begin n.st = r.st; stall = 1'b1; end
            C_BKPT: rd({27'd0, ry, 2'b00}, 3'd2, 3'd7, S_BKPT);
            default: begin n.trace = 1'b0; exc(d.vec, 4'd0, r.ipc); end          // C_EXC
            endcase
        end

        // Waiting for a word costs extra if it has to come over the bus.
        if (starved && fetching) stall = 1'b1;
        if (stall) n.budget = r.budget + (n.budget - (r.budget - 9'sd1));
        // A word that never came: the instruction cannot go on.
        if ((tk != 0 && qe[0]) || (tk == 2'd2 && qe[1])) begin
            breq = 1'b0; rfwe = 1'b0; flush = 1'b0; tk = 2'd0;
            fault(8'd2, 16'h5000 | {13'd0, r.s, 2'b10}, qe[0] ? pcq : pcq + 32'd2, r.st == S_FIN ? pcq : r.ipc);
        end
    end

    always_ff @(posedge clk)
        if (cpu_rst) begin
            r.st <= S_RES0; r.ret <= S_FIN; r.d <= IDLE; r.s <= 1'b1; r.im <= 3'd7; r.g0 <= 1'b1;
            r.ir <= '0; r.ipc <= '0; r.ea <= '0; r.m <= '0; r.m2 <= '0; r.ext <= '0; r.fx <= '0; r.xi <= '0;
            r.budget <= '0; r.rqa <= '0; r.rqd <= '0; r.ccr <= '0; r.vbr <= '0; r.caar <= '0; r.cacr <= '0;
            r.sfc <= '0; r.dfc <= '0; r.mask <= '0; r.cnt <= '0; r.mmr <= '0; r.index <= '0; r.bfo <= '0; r.bfw <= '0; r.bf <= '0;
            r.pwr <= '0; r.pwd <= '0; r.vec <= '0; r.fmt <= '0; r.xpc <= '0; r.srs <= '0; r.ssw <= '0; r.fa <= '0;
            r.fd <= '0; r.lvl <= '0; r.jr0 <= '0; r.jr1 <= '0; r.jd0 <= '0; r.jd1 <= '0; r.eapc <= '0; r.e2 <= '0;
            r.e2_done <= '0; r.lock <= '0; r.t1 <= '0; r.t0 <= '0; r.ms <= '0; r.mmv <= '0; r.pw <= '0;
            r.intr <= '0; r.trace <= '0; r.trace_flow <= '0; r.flow <= '0; r.rqn <= '0; r.rqfc <= '0; r.je <= '0;
        end else if (ce) r <= n;

    assign reset_out = r.st == S_RSTI;
    assign halt_out  = r.st == S_HALT;
endmodule
// verilator lint_on MULTIDRIVEN

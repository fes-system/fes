// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020 and 68EC030: registers, addressing, instruction sequencing and exceptions.
// m68020.sv and m68ec030.sv are the processors, with their pins.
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
// The sequencer does not compute addresses or data itself. It selects what goes
// into the one address adder and into each register, and the datapath below it
// does the work. That is what keeps the processor small: a new step should
// use the selects that are there.
//
// The helper functions of the sequencer are called from its always_comb only.
// verilator lint_off MULTIDRIVEN
module m680x0
    import m68020_pkg::*;
#(
    parameter bit M68030 = 1'b0,        // data cache, bursts and synchronous cycles
    parameter bit MMU = 1'b0,           // and the 68030's address translation
    parameter bit COPROCESSOR = 1'b0    // the coprocessor interface
) (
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
    input  logic        sterm_n, ciin_n, cback_n,       // 68030 only, as is CBREQ
    output logic        cbreq_n, ciout_n,
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n,
    output logic        bus_oe,         // low while another master has the bus
    input  logic        cdis_n,         // low disables the caches
    input  logic        reset_in_n, halt_in_n,
    output logic        reset_out,      // the RESET instruction, active high
    output logic        halt_out        // double bus fault
);
    typedef enum logic [6:0] {
        S_START, S_EA0, S_EA1, S_EAX, S_EABD, S_EAOD, S_EXEC, S_RDI, S_RDW, S_WRI, S_FIN, S_MVD,
        S_TM1, S_TM2, S_MD, S_MD2, S_MML, S_MMS, S_MME, S_MPR, S_MPW, S_RTS, S_RTR, S_LINK, S_UNLK,
        S_CK1, S_CK2, S_CAS1, S_C2A, S_C2B, S_C2C, S_C2D, S_C2W, S_TAS1, S_BF0, S_BF1, S_BF2, S_BF4,
        S_BF5, S_BF6, S_MVS, S_STOP, S_RSTI, S_BKPT,
        S_RTE0, S_RTE1, S_RTE2, S_RTE3, S_RTB0, S_RTB1, S_RTB2, S_RTB3, S_RTV, S_RTC, S_RTF, S_RTG, S_RTH,
        S_INT, S_X0, S_X1, S_X2, S_X3, S_X4, S_X5, S_RES0, S_RES1, S_RES2, S_HALT,
        S_MMU, S_MMW,
        // Coprocessors: the dialogue, then what the primitives ask for, then save and restore.
        S_CP0, S_CPI, S_CPJ, S_CPQ, S_CPR, S_CPD, S_CPN, S_CPA, S_CPX, S_CPB, S_CPV,
        S_CPE, S_CPL, S_CPM, S_CPS, S_CPT, S_CPG, S_CPH, S_CPC, S_CPF, S_CPU, S_CPW, S_CPY, S_CPK, S_CPO, S_CPP, S_CPZ, S_CPZ2,
        S_CSA, S_CSB, S_CSC, S_CSD, S_CRA, S_CRB, S_CRC, S_CRD, S_RT90, S_RT91, S_RT92, S_RT93
    } state_t;

    // The datapath's selects. -------------------------------------------------------
    typedef enum logic [3:0] {                          // address adder, first operand
        X_0, X_DA, X_DB, X_EA, X_M, X_M2, X_PC, X_VBR, X_CAAR, X_BFO
    } xsel_t;
    typedef enum logic [2:0] {Y_0, Y_W, Y_L, Y_B, Y_EXT, Y_BFO} ysel_t; // words of the program, bit field offset
    typedef enum logic [1:0] {Z_K, Z_XV, Z_XI} zsel_t;                  // constant, index
    typedef enum logic [3:0] {AB_AGU, AB_DA, AB_DB, AB_DX, AB_EA, AB_RQ, AB_INT, AB_FA, AB_CP} absel_t;   // bus address
    typedef enum logic [3:0] {                          // write data
        W_RES, W_M2, W_XI, W_DA, W_DB, W_DX, W_EA, W_PC, W_AGU, W_SR, W_FR, W_BF, W_RQ, W_AC, W_IPC
    } wsel_t;
    typedef enum logic [2:0] {R_AGU, R_RES, R_M, R_M2, R_LO, R_HI, R_HILO, R_SR} rsel_t;    // register write
    typedef enum logic [1:0] {PW_M2, PW_LO, PW_HI} psel_t;              // second register write
    typedef enum logic [2:0] {EA_KEEP, EA_AB, EA_AGU, EA_DA, EA_M} easel_t;
    typedef enum logic [3:0] {M_KEEP, M_BUS, M_DA, M_M2, M_IML, M_IMW, M_BF, M_FD, M_RQ, M_LAST, M_IPC} msel_t;
    typedef enum logic [2:0] {M2_KEEP, M2_M, M2_BUS, M2_DB, M2_AGU, M2_RES, M2_BF, M2_SHIFT} m2sel_t;
    typedef enum logic [2:0] {XI_KEEP, XI_0, XI_XV, XI_AGU, XI_M} xisel_t;
    typedef enum logic [1:0] {J_BR, J_M, J_EA, J_PC} jsel_t;            // where to go on
    typedef enum logic [1:0] {XP_KEEP, XP_IPC, XP_PC, XP_JMP} xpsel_t;              // PC in a frame
    typedef enum logic [2:0] {FA_KEEP, FA_JMP, FA_BUS, FA_WR, FA_QPC, FA_AGU} fasel_t;      // fault address
    typedef enum logic [1:0] {FD_KEEP, FD_WR, FD_PART, FD_M} fdsel_t;   // write data, or what the instruction had

    typedef struct {
        state_t      st, ret;           // ret: where a bus cycle goes on
        logic [15:0] ir;
        dec_t        d;
        logic        eapc;              // the operand is in program space
        logic        e2, e2_done;       // working on MOVE's destination
        logic [15:0] fx;                // full format extension word
        logic signed [8:0] budget;
        // Bus cycle that waits for its turn.
        logic [2:0]  rqn, rqfc;
        logic        lock;
        // Status.
        logic        t1, t0, s, ms;
        logic [2:0]  im;
        logic [4:0]  ccr;
        logic [13:0] cacr;
        logic [2:0]  sfc, dfc;
        // Instruction helpers.
        logic [15:0] mask;
        logic [9:0]  cnt;
        logic        mmv;               // m holds a word for register mmr
        logic [3:0]  mmr;
        logic [5:0]  bfw;
        logic        pw;                // a second register write, done in S_FIN
        psel_t       pws;
        logic [3:0]  pwr;
        // Exceptions.
        logic [7:0]  vec;
        logic [3:0]  fmt;
        logic [15:0] srs, ssw;
        logic        intr, g0, trace, trace_flow, flow;
        logic [2:0]  lvl;
        // Where the instruction goes on after a bus error, until it is in the frame.
        logic        c_on;              // it does; otherwise RTE starts at the PC
        state_t      c_st;
        logic [9:0]  c_cnt;
        logic        c_trace;
        logic        c_wait, c_we;      // with a bus cycle that had to wait: address in m, data in bfo
        logic [4:0]  c_rq;              // its size and function code
        logic        part;              // the read that waits has some of its bytes already, in fd
        logic        late;              // a write from before the bus error may still fail
    } reg_t;
    reg_t r, n;
    logic [31:0] ipc;                   // address of the instruction
    logic [31:0] ea, m, m2, ext, xi;    // address, operands, words after the opcode, scaled index
    logic [31:0] rqa, rqd;              // the bus cycle that waits
    logic [31:0] vbr, caar;
    ac_t         ac [2];                // 68030: access control registers, and what PTEST found
    logic        ac_hit;
    logic        ac_we, ptest;
    logic [31:0] tc;                    // MMU: translation control and the root pointers
    logic [63:0] crp, srp;
    logic        mmu_busy, mmu_flush;
    logic [15:0] mmu_status;
    logic [31:0] mmu_last;
    logic [2:0]  ptest_fc;
    logic [31:0] bfo;                   // bit field: offset, bytes
    logic [39:0] bf;
    logic [31:0] xpc, fa, fd;           // exceptions: PC, fault address, write data or part of a read
    localparam logic [3:0] VERSION = 4'h1;                      // of the long frame's inner state
    localparam dec_t IDLE = '{cls: C_NOP, op: A_MOVE, size: SZ_L, eam: E_NONE, pre: P_NONE, asel: O_E, bx: 1'b0,
        bxa: 1'b0, dst: D_NONE, asext: 1'b0, priv: 1'b0, vec: 8'd0, t: 7'd0, early: 2'd0, cea: 1'b0, head: 1'b0};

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
    wire mid = COPROCESSOR && r.fmt == 4'h9;            // its frame
    wire [2:0] int_level = nmi ? 3'd7 : level;                  // level 7 stays pending if the pins change again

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
    logic [31:0] flush_pc, pcq, pcn;
    logic [1:0]  tk, qe;
    logic [15:0] q0, q1;
    logic [2:0]  qn, if_fc;
    logic        if_req, if_avail, if_done, if_err;
    logic [31:0] if_addr, rdata;
    logic       fetching;
    logic        if_line, if_inhibit, if_filling, if_fill;
    logic [1:0]  if_index;
    logic [31:0] if_data;
    m68020_fetch #(.LINES(M68030)) fetch (.clk, .rst(cpu_rst), .ce, .flush, .flush_pc, .flush_super(r.st == S_RTC || (COPROCESSOR && r.st == S_RT92) ? r.srs[13] : n.s), .take(tk), .q0, .q1, .qe, .qn,
        .pc(pcq), .pc_next(pcn), .busy(fetching), .enable(r.cacr[0] && cdis_n), .freeze(r.cacr[1]), .clear(cclear), .clear_entry(centry),
        .entry(caar[7:2]), .req(if_req), .addr(if_addr), .fc(if_fc), .avail(if_avail), .done(if_done),
        .err(if_err), .data(if_data),
        .burst(r.cacr[4]), .want_line(if_line), .inhibit(if_inhibit), .filling(if_filling), .fill(if_fill), .fill_index(if_index));

    logic        in_exc, breq, bwe, block, biack, avail, bdone, berr, bextra, writing, autovec, wr_fault, wr_clear;
    logic [31:0] baddr, bdata, now_addr, now_part, f_addr, f_data;
    logic [2:0]  bn, bfc, now_left, f_fc, f_left;
    logic        dclear, dentry, look_hit;       // a waiting read that the data cache can answer
    logic        probing;                        // PTEST, PLOAD or PFLUSH; declared before the port that takes it
    // Frames are written even if a write from before has failed; it is reported afterwards.
    assign in_exc = r.st inside {[S_INT:S_X5]} || (r.st inside {S_RDI, S_WRI} && r.ret inside {[S_INT:S_X5]});
    wire  [31:0] bpart = (r.st == S_RTH && !r.c_wait) || (r.st == S_RDI && r.part) ? fd : '0;
    // The end of these reads does part of the next step too, which only S_RDW knows: CMPM, and a
    // MOVE from memory that has its destination already. So they wait for the bus.
    wire         joined = (r.ret == S_TM1 && d.op == A_CMP) || (r.ret == S_EXEC && r.e2_done);
    generate if (M68030) begin : g_030
        m68030_bus #(.MMU(MMU)) bus (.clk, .rst(cpu_rst), .clk_en_p, .clk_en_n, .req(breq), .we(bwe), .lock(block), .iack(biack),
            .addr(baddr), .nbytes(bn), .wdata(bdata), .fc(bfc), .avail, .keep_going(in_exc), .done(bdone), .err(berr), .extra(bextra),
            .rdata, .autovec, .writing, .now_addr, .now_left, .now_part,
            .part(bpart), .wr_fault, .wr_fault_clear(wr_clear), .f_addr, .f_data, .f_fc, .f_left,
            .if_req, .if_addr, .if_fc, .if_avail, .if_done, .if_err, .if_burst(if_line), .if_inhibit, .if_filling, .if_fill, .if_index, .if_data,
            .look(r.st == S_RDI && !r.lock && !joined && !(probing && r.ret == S_MMU)), .look_addr(rqa), .look_left(r.rqn), .look_fc(r.rqfc), .look_hit,
            .d_enable(r.cacr[8] && cdis_n), .d_freeze(r.cacr[9]), .d_burst(r.cacr[12]), .d_allocate(r.cacr[13]), .d_clear(dclear), .d_clear_entry(dentry),
            .d_entry(caar[7:2]), .ac0(ac[0]), .ac1(ac[1]), .ciout_n,
            .tc, .crp, .srp, .flush(mmu_flush), .probe, .probe_wr(!ext[9]), .probe_op(ext[15] ? MMU_TEST : ext[12:10] == 3'd0 ? MMU_LOAD : MMU_FLUSH),
            .probe_level(ext[12:10]), .probe_mask(ext[7:5]), .mmu_busy, .mmu_status, .mmu_last,
            .pin_a(addr), .pin_fc(fc), .pin_siz(siz), .pin_as_n(as_n), .pin_ds_n(ds_n), .pin_rw(rw), .pin_rmc_n(rmc_n),
            .pin_d(data_out), .pin_oe(data_oe), .bus_oe,
            .d_in(data_in), .dsack_n, .sterm_n, .cback_n, .ciin_n, .cbreq_n, .berr_n, .halt_n(halt_in_n), .br_n, .avec_n, .bg_n);
    end else begin : g_020
        m68020_bus bus (.clk, .rst(cpu_rst), .clk_en_p, .clk_en_n, .req(breq), .we(bwe), .lock(block), .iack(biack),
            .addr(baddr), .nbytes(bn), .wdata(bdata), .fc(bfc), .avail, .keep_going(in_exc), .done(bdone), .err(berr), .extra(bextra),
            .rdata, .autovec, .writing, .now_addr, .now_left, .now_part,
            .part(bpart), .wr_fault, .wr_fault_clear(wr_clear), .f_addr, .f_data, .f_fc, .f_left,
            .if_req, .if_addr, .if_fc, .if_avail, .if_done, .if_err,
            .a(addr), .pin_fc(fc), .siz, .as_n, .ds_n, .rw, .rmc_n, .d_out(data_out), .d_oe(data_oe), .bus_oe,
            .d_in(data_in), .dsack_n, .berr_n, .halt_n(halt_in_n), .br_n, .avec_n, .bg_n);
        assign if_data = rdata;
        assign {if_inhibit, if_filling, if_fill, if_index, look_hit} = '0;
        assign cbreq_n = 1'b1;
        assign ciout_n = 1'b1;
        assign {mmu_busy, mmu_status, mmu_last} = '0;
    end endgenerate

    dec_t        dec, dec_020;
    wire  [15:0] dec_ir = r.st == S_BKPT || r.st == S_RTC || (COPROCESSOR && r.st == S_RT91) ? m[15:0] : q0;
    m68020_decode #(.M68030(M68030), .COPROCESSOR(COPROCESSOR)) decode (.ir(dec_ir), .d(dec_020));
    generate if (M68030) begin : g_030_clocks
        logic [6:0] t;
        logic [1:0] early;
        logic       cea, head;
        m68030_clocks clocks (.ir(dec_ir), .d(dec_020), .t, .early, .cea, .head);
        always_comb begin dec = dec_020; dec.t = t; dec.early = early; dec.cea = cea; dec.head = head; end
    end else begin : g_020_clocks
        assign dec = dec_020;
    end endgenerate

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
    wire is_cp = COPROCESSOR && d.cls == C_CP;          // a coprocessor instruction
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
                pb = {2'b00, ext[14:12]};
                if (first && r.st == S_EA0 && reg_op || r.st == S_EXEC) px = {2'b00, ext[2:0]};
            end
            C_CHK2: pb = phys(ext[15:12]);
            C_CAS: begin
                pb = {2'b00, ext[2:0]};
                if (r.st == S_CAS1) px = {2'b00, ext[8:6]};
            end
            C_CAS2: begin
                pb = r.st == S_C2C ? {2'b00, ext[18:16]} : {2'b00, ext[2:0]};
                px = phys(first || r.st == S_EXEC || r.st == S_C2D ? ext[31:28] : ext[15:12]);
                pa = r.st == S_C2D ? {2'b00, ext[24:22]} : {2'b00, ext[8:6]};
            end
            C_MOVEM: begin pb = phys(mm_reg); if (r.st == S_MML) pa = phys(r.mmr); end
            C_BF: begin
                pb = r.st == S_BF4 ? {2'b00, ext[14:12]} : {2'b00, ext[8:6]};
                if (r.st == S_BF0) px = {2'b00, ext[2:0]};
                if (r.st == S_BF0) pa = {2'b00, ry};
            end
            C_MMU: pb = {2'b00, ext[2:0]};
            C_CP: if (COPROCESSOR) begin
                if (cp_cond && r.ir[5:4] == 2'd0) pa = {2'b00, ry};
                case (r.st)
                    S_CPO, S_CPP: pb = phys(r.st == S_CPO ? mm_bit : r.mmr);
                    S_CPC:        pb = m[2:0] == 3'd0 ? P_USP : m[2:0] == 3'd3 ? P_MSP : P_ISP;
                    default:      pb = phys(prim[12:8] == 5'h0C ? prim[3:0] : prim[12:8] == 5'h0E ? 4'd15 : {r.ir[3], ry});
                endcase
            end
            C_MOVEC, C_MOVES: begin
                pb = phys(ext[15:12]);
                if (d.cls == C_MOVEC) pa = ext[2:0] == 3'd0 ? P_USP : ext[2:0] == 3'd3 ? P_MSP : P_ISP;
            end
            default: ;
        endcase
        if (r.st inside {S_X1, S_X2, S_RTC, S_RTF, S_RTG, S_RTH} || (COPROCESSOR && r.st inside {S_RT92, S_RT93})) pb = phys(4'd15);
    end

    // ALU operands. ---------------------------------------------------------------------
    logic [31:0] op_e, alu_a, alu_b, res;
    size_t       alu_size, res_size;
    logic [4:0]  nccr;
    logic        cond;
    assign op_e = first ? da : r.st == S_RDW ? rdata : m;
    wire [31:0] quick = {28'd0, rx == 3'd0, rx};
    always_comb begin
        alu_b = d.bx ? db : op_e;
        case (d.asel)
            O_X:     alu_a = db;
            O_EXT:   alu_a = ext;
            O_Q:     alu_a = r.ir[15:12] == 4'h7 ? {{24{r.ir[7]}}, r.ir[7:0]} : quick;
            O_ONE:   alu_a = 32'd1;
            O_COUNT: alu_a = r.ir[5] ? db : quick;
            default: alu_a = d.asext ? {{16{op_e[15]}}, op_e[15:0]} : op_e;
        endcase
        alu_size = d.bxa ? SZ_L : d.size;
        res_size = d.op == A_PACK ? SZ_B : d.op == A_UNPK ? SZ_W : alu_size;
        case (d.cls)
            C_TWOMEM: begin alu_a = r.st == S_TM1 ? ext : m2; alu_b = m; end
            C_BF:     begin alu_a = {26'd0, bf_by}; alu_b = r.st == S_BF0 ? da : r.st == S_BF5 ? m : bf_op == 3'd7 ? db : m2; end
            C_MOVEP:  begin alu_a = {27'd0, r.cnt[1:0], 3'b000}; alu_b = db; end
            C_CAS:    begin alu_a = db; alu_b = m; end
            C_CAS2:   begin alu_a = db; alu_b = r.st == S_C2C ? m2 : m; end
            default: ;
        endcase
    end
    aluop_t alu_op;
    always_comb
        case (d.cls)
            C_CAS2:  alu_op = A_CMP;
            C_MOVEP: alu_op = A_LSR;
            C_BF:    alu_op = r.st == S_BF0 ? A_ROL : r.st == S_BF5 ? A_ROR : bf_op == 3'd7 ? A_LSL :
                              bf_op == 3'd3 ? A_ASR : A_LSR;
            default: alu_op = d.op;
        endcase
    m68020_alu alu (.op(alu_op), .size(d.cls == C_BF || d.cls == C_MOVEP ? SZ_L : alu_size), .a(alu_a), .b(alu_b), .cond, .ccr(r.ccr), .res, .nccr);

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
    wire         md_signed = md_long ? ext[11] : r.ir[8];
    wire  [31:0] md_b = md_long ? op_e : {{16{md_signed && op_e[15]}}, op_e[15:0]};
    wire  [31:0] md_a = md_long || md_div ? db : {{16{md_signed && db[15]}}, db[15:0]};
    wire  [31:0] md_h = md_long && ext[10] ? dx : {32{md_signed && db[31]}};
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
    wire [2:0] rqleft  = {r.ssw[5:4] == 0, r.ssw[5:4]};         // bytes that a faulted cycle left

    // Index register of the extension word in q0.
    wire [31:0] xval = (q0[11] ? dx : sx16(dx[15:0])) << q0[10:9];

    // MOVE's destination, if its address takes one step.
    logic        mvd_ok;
    logic [1:0]  mvd_words;
    wire         mvd_inc = r.ir[8:6] == 3'd3, mvd_dec = r.ir[8:6] == 3'd4;
    always_comb begin
        mvd_ok = 1'b1; mvd_words = 2'd0;
        case (r.ir[8:6])
            3'd2, 3'd3, 3'd4: ;
            3'd5: mvd_words = 2'd1;
            3'd7: mvd_words = r.ir[9] ? 2'd2 : 2'd1;
            default: mvd_ok = 1'b0;
        endcase
        if (qn < {1'b0, mvd_words}) mvd_ok = 1'b0;
    end
    wire         mvd_bad = (mvd_words != 0 && qe[0]) || (mvd_words == 2'd2 && qe[1]);   // its words are a bus error

    // Bit fields. The field is worked on at the top of a long word. The ALU does the long shifts.
    wire [2:0]  bf_op   = r.ir[10:8];
    wire [31:0] bfo_in  = ext[11] ? db : {27'd0, ext[10:6]};
    wire [5:0]  bf_by   = r.st == S_BF0 ? {1'b0, bfo_in[4:0]} : r.st == S_BF5 ? {1'b0, bfo[4:0]} : 6'd32 - r.bfw;
    wire [31:0] bf_mask = ~(32'hFFFF_FFFF >> r.bfw);
    wire        bf_dn   = r.ir[5:3] == 3'd0;
    wire [2:0]  bf_bo   = bfo[2:0];
    wire [5:0]  bf_bits = {3'd0, bf_bo} + r.bfw;                 // from the first byte's top
    wire [2:0]  bf_n    = 3'((bf_bits + 6'd7) >> 3);             // bytes, 1 to 5
    wire        bf_5    = bf_n == 3'd5;
    wire [2:0]  bf_n4   = bf_5 ? 3'd4 : bf_n;
    wire [4:0]  bf_pad  = {2'(3'd4 - bf_n4), 3'b000};
    wire [31:0] bf_in   = m2 & bf_mask;
    logic [5:0] bf_lz;
    always_comb begin
        bf_lz = r.bfw;
        for (int i = 0; i < 32; i++) if (bf_in[i]) bf_lz = 6'(31 - i);
    end
    logic [31:0] bf_new;
    always_comb
        case (bf_op)
            3'd2:    bf_new = m2 ^ bf_mask;
            3'd4:    bf_new = m2 & ~bf_mask;
            3'd6:    bf_new = m2 | bf_mask;
            default: bf_new = (m2 & ~bf_mask) | (res & bf_mask);
        endcase
    wire [39:0] bf_put_m = {bf_mask, 8'd0} >> bf_bo;
    wire [39:0] bf_put   = (bf & ~bf_put_m) | (({bf_new, 8'd0} >> bf_bo) & bf_put_m);
    wire [39:0] bf_get   = r.cnt[0] ? {bf[39:8], m[7:0]} : {m, 8'd0} << bf_pad;

    // The 68030 starts on the address while it takes the immediate word before it. Absolute
    // addresses and a second immediate need words themselves.
    wire ea_now = M68030 && d.eam != E_NONE && !reg_op && (r.ir[5:3] != 3'd7 || r.ir[2:1] == 2'd1) && !(d.cls == C_MOVEM && (mm_pre || mm_post));

    // The MMU's instructions. PTEST, PLOAD and PFLUSH go through the bus controller, as a read
    // without a bus cycle; PMOVE's operand is an ordinary one.
    wire probe_op = ext[15:13] == 3'b100 || ext[15:13] == 3'b001;
    assign probing = MMU && d.cls == C_MMU && probe_op;
    wire probe    = probing && go_ret == S_MMU;
    wire mmu_ea   = d.eam != E_NONE;
    wire mmu_wide = ext[15:11] == 5'b01001;                      // CRP and SRP
    logic mmu_ok;
    always_comb
        case (ext[15:13])
            3'b000:  mmu_ok = mmu_ea && ext[12:11] == 2'b01;                        // TTx
            3'b010:  mmu_ok = mmu_ea && (ext[12:10] == 3'd0 || ext[12:11] == 2'b01);    // TC, SRP, CRP
            3'b011:  mmu_ok = mmu_ea && ext[12:10] == 3'd0;                         // MMUSR
            3'b001:  mmu_ok = ext[12:10] inside {3'd1, 3'd4} || (mmu_ea && ext[12:10] inside {3'd0, 3'd6});
            3'b100:  mmu_ok = mmu_ea && !(ext[12:10] == 3'd0 && ext[8]);
            default: mmu_ok = 1'b0;
        endcase
    // A TC that turns translation on has to account for all 32 address bits.
    logic [6:0] tc_sum;
    always_comb begin
        tc_sum = {3'd0, m[23:20]} + {3'd0, m[19:16]} + {3'd0, m[15:12]};
        if (m[15:12] != 0) begin
            tc_sum += {3'd0, m[11:8]};
            if (m[11:8] != 0) begin
                tc_sum += {3'd0, m[7:4]};
                if (m[7:4] != 0) tc_sum += {3'd0, m[3:0]};
            end
        end
    end
    wire mmu_bad = mmu_wide ? m2[1:0] == 0 : ext[15:10] == 6'b010000 && m[31] && (tc_sum != 7'd32 || !m[23]);

    // Coprocessors. ext holds the response primitive or the format word once there is one, and xi the
    // address that the effective address gave last.
    wire [15:0] prim    = ext[15:0];
    wire [7:0]  cp_len  = prim[7:0];
    wire        cp_gen  = r.ir[8:6] == 3'd0, cp_cond = !r.ir[8] && !cp_gen;
    wire        cp_save = r.ir[8:6] == 3'd4, cp_rest = r.ir[8:6] == 3'd5;
    wire        cp_from = prim[13] && !cp_rest;                  // the data comes from the coprocessor
    wire        cp_regs = cp_gen && prim[12:8] == 5'h01;         // its registers
    wire        cp_more = r.trace || (r.flow && r.trace_flow);   // a trace waits for the coprocessor to finish
    wire [2:0]  cp_part = r.cnt[7:2] != 0 ? 3'd4 : {1'b0, r.cnt[1:0]};
    wire signed [10:0] cp_an = {3'd0, cp_cond || cp_len == 8'd1 ? {6'd0, ry == 3'd7, ry != 3'd7} : cp_len};
    wire signed [10:0] cp_frame = {2'd0, prim[15:8] == 8'd0 ? 9'd4 : {1'b0, cp_len} + 9'd4};   // with the format word
    wire        cp_short = cp_len == 8'd1 || cp_len == 8'd2 || cp_len == 8'd4;
    size_t      cp_size;
    assign      cp_size = cp_len[0] ? SZ_B : cp_len[1] ? SZ_W : SZ_L;
    // The kinds of effective addresses, for the primitives that name one.
    wire cp_m7   = r.ir[5:3] == 3'd7;
    wire cp_pcr  = cp_m7 && (ry == 3'd2 || ry == 3'd3), cp_imm = cp_m7 && ry == 3'd4;
    wire cp_any  = !cp_m7 || ry <= 3'd4;
    wire cp_alt  = cp_any && !cp_pcr && !cp_imm;
    wire cp_ctl  = r.ir[5:3] == 3'd2 || r.ir[5:3] == 3'd5 || r.ir[5:3] == 3'd6 || (cp_m7 && ry <= 3'd3);
    logic cp_fits;
    always_comb
        case (prim[9:8])
            2'd0:    cp_fits = cp_ctl;
            2'd1:    cp_fits = cp_any && r.ir[5:3] != 3'd1;
            2'd2:    cp_fits = cp_any && !e_reg;
            default: cp_fits = cp_any;
        endcase
    function automatic logic cp_invalid(input logic [15:0] f);   // a format word; "not ready" is not one
        return f[15:8] != 8'd0 && (f[15:12] == 4'd0 || f[1:0] != 2'd0);
    endfunction

    // This instruction ends one clock before its write, for a next one that can use the clock.
    wire tail = M68030 && d.early == 2'd1;

    // The sequencer. --------------------------------------------------------------------------
    logic ex, stall, starved;
    logic [15:0] srv;                   // status register, or a small control register
    // A bus cycle, a jump, a fault. A fault wins over a bus cycle, and that over n.st.
    logic        go, flt, jmp;
    state_t      go_ret;
    logic        load;                  // a new instruction's clocks
    logic signed [8:0] dl;              // clocks on top of the instruction's own
    wire  signed [8:0] base = r.budget == -9'sd256 ? r.budget : r.budget - 9'sd1;    // a long wait must not wrap it
    logic signed [8:0] left;
    // Selects.
    xsel_t       xs;
    ysel_t       ys;
    zsel_t       zs;
    logic signed [10:0] k;
    absel_t      as;
    wsel_t       ws;
    rsel_t       rs;
    logic        rold, rsx;             // the register's old value is da, not db; sign extend
    size_t       rsz;
    easel_t      es;
    msel_t       mss;
    m2sel_t      m2s;
    xisel_t      xis;
    jsel_t       js;
    xpsel_t      xps;
    fasel_t      fas;
    fdsel_t      fds;
    logic        ext_we, ext_m, bf0, bfo_m, bfo_rq, bf2, bf4, vbr_we, caar_we, ipc_we, ipc_m;

    logic [4:0]  cir;                   // coprocessor interface register

    // Constants for the address adder.
    function automatic logic signed [10:0] inc(input size_t s, input logic [2:0] g);
        return s == SZ_B ? (g == 3'd7 ? 11'sd2 : 11'sd1) : s == SZ_W ? 11'sd2 : 11'sd4;
    endfunction
    function automatic void sum(input xsel_t x, input ysel_t y, input logic signed [10:0] c);
        xs = x; ys = y; zs = Z_K; k = c;
    endfunction
    // Register write.
    function automatic void w_reg(input logic [3:0] g, input rsel_t v);
        rfwe = 1'b1; rfwa = phys(g); rs = v;
    endfunction
    function automatic void w_part(input logic [3:0] g, input rsel_t v, input size_t s, input logic a);
        w_reg(g, v); rsz = s; rold = a;
    endfunction
    function automatic void w_an(input logic [2:0] g);                      // from the address adder
        w_reg({1'b1, g}, R_AGU);
    endfunction
    function automatic void rd(input absel_t a, input logic [2:0] cnt, input logic [2:0] f, input state_t ret);
        go = 1'b1; bwe = 1'b0; as = a; bn = cnt; bfc = f; go_ret = ret;
    endfunction
    function automatic void wr(input absel_t a, input logic [2:0] cnt, input wsel_t v, input logic [2:0] f,
                               input state_t ret);
        go = 1'b1; bwe = 1'b1; as = a; bn = cnt; bfc = f; ws = v; go_ret = ret;
    endfunction
    function automatic void exc(input logic [7:0] v, input logic [3:0] f, input xpsel_t pc);
        n.vec = v; n.fmt = f; xps = pc; n.st = S_X0; n.intr = 1'b0;
    endfunction
    function automatic void interrupt(input logic [3:0] f);
        exc(8'd0, f, XP_PC); n.lvl = int_level; nmi_ack = int_level == 3'd7; n.intr = 1'b1;
        rd(AB_INT, 3'd1, 3'd7, S_INT); biack = 1'b1;
    endfunction
    // Coprocessor interface registers.
    function automatic void cp_rd(input logic [4:0] g, input logic [2:0] cnt, input state_t ret);
        cir = g; rd(AB_CP, cnt, 3'd7, ret);
    endfunction
    function automatic void cp_wr(input logic [4:0] g, input logic [2:0] cnt, input wsel_t v, input state_t ret);
        cir = g; wr(AB_CP, cnt, v, 3'd7, ret);
    endfunction
    function automatic void cp_abort();
        srv = 16'd1; cp_wr(5'h02, 3'd2, W_SR, S_CPA);
    endfunction
    // An exception in the middle of the dialogue. The frame keeps the trace for later.
    function automatic void cp_mid(); n.c_trace = r.trace; n.trace = 1'b0; endfunction
    function automatic void cp_violation(); exc(8'd13, 4'd9, XP_PC); cp_mid(); endfunction
    function automatic void cp_line_f(); exc(8'd11, 4'd0, XP_IPC); n.trace = 1'b0; endfunction
    // Works out the effective address, for S_CPE.
    function automatic void cp_ea();
        n.eapc = 1'b0; n.st = S_CPE;
        case (r.ir[5:3])
            3'd3: begin sum(X_DA, Y_0, cp_an); es = EA_DA; if (!cp_rest && !cp_regs) w_an(ry); end
            3'd4: begin sum(X_DA, Y_0, cp_save ? -cp_frame : -cp_an); es = EA_AGU; if (!cp_regs) w_an(ry); end
            default: n.st = S_EA0;
        endcase
    endfunction
    // Bus and address errors.
    function automatic void fault(input logic [7:0] v, input logic [15:0] w, input fasel_t a, input xpsel_t pc);
        exc(v, 4'hB, pc);
        n.ssw = w; fas = a; n.g0 = 1'b1; n.trace = 1'b0; n.lock = 1'b0; {n.c_on, n.c_wait} = '0; n.late = writing || wr_fault; flt = 1'b1;
    endfunction
    // And the instruction goes on in state st once a handler has dealt with it.
    function automatic void resume(input state_t st);
        n.c_on = 1'b1; n.c_st = st; n.c_cnt = {COPROCESSOR ? r.cnt[9:3] : 7'd0, r.cnt[2:0]}; n.c_trace = r.trace;
    endfunction
    // A write failed that an earlier step had handed over.
    function automatic void late_write(input xpsel_t pc);
        wr_clear = 1'b1; fds = FD_WR;
        fault(8'd2, {8'h01, 1'b0, 1'b0, f_left[1:0], 1'b0, f_fc}, FA_WR, pc);
        n.late = 1'b0;
    endfunction
    function automatic void jump(input jsel_t j);
        n.flow = 1'b1; js = j; jmp = 1'b1;
        if (j == J_BR ? br_d[0] : j == J_M ? m[0] : j == J_EA && ea[0]) begin
            rfwe = 1'b0; fault(8'd3, 16'h5000 | {13'd0, n.s, 2'b10}, FA_JMP, XP_JMP);
        end
    endfunction
    function automatic void set_sr(input logic [15:0] v);
        {n.t1, n.t0, n.s, n.ms} = v[15:12]; n.im = v[10:8]; n.ccr = v[4:0];
    endfunction
    function automatic void ea_final(input absel_t a);
        es = EA_AB;
        if (r.e2) wr(a, nb(d.size), W_RES, fc_data, S_FIN);
        else begin
            as = a;
            if (d.eam == E_ADDR) n.st = S_EXEC;
            else rd(a, nb(d.size), n.eapc ? fc_prog : fc_data, S_EXEC);
        end
    endfunction
    // Clocks of the address, from the tables for fetching and calculating one, and for jumps. The
    // 68030 has other tables for an instruction with an immediate word or long word before the address.
    function automatic void cost(input logic [8:0] fea, input logic [8:0] calc, input logic [8:0] jc,
                                 input logic [8:0] fea3, input logic [8:0] calc3,
                                 input logic [8:0] feaw, input logic [8:0] calcw, input logic [8:0] feal);
        if (d.cls == C_JMP || d.cls == C_JSR) dl = jc;
        else if (!M68030)        dl = d.cea ? calc : fea;
        else if (d.pre == P_LONG) dl = feal;
        else if (d.pre == P_WORD) dl = d.cea ? calcw : feaw;
        else                     dl = d.cea ? calc3 : fea3;
    endfunction
    // The address of MOVE's destination, and its address register afterwards.
    function automatic absel_t mvd_sel();
        case (r.ir[8:6])
            3'd5:    sum(X_DB, Y_W, '0);
            3'd7:    sum(X_0, r.ir[9] ? Y_L : Y_W, '0);
            default: sum(X_DB, Y_0, mvd_dec ? -inc(d.size, rx) : inc(d.size, rx));
        endcase
        return r.ir[8:7] == 2'd1 ? AB_DB : AB_AGU;
    endfunction

    // Displacement of a branch.
    wire        br_w = is_cp ? r.ir[7:6] != 2'd3 : r.ir[7:0] == 8'h00 || d.cls == C_DBCC;
    wire        br_l = is_cp ? r.ir[7:6] == 2'd3 : r.ir[7:0] == 8'hFF && d.cls != C_DBCC;
    wire [31:0] br_d = br_w ? sx16(q0) : br_l ? {q0, q1} : {{24{r.ir[7]}}, r.ir[7:0]};
    wire [1:0]  br_len = br_w ? 2'd1 : br_l ? 2'd2 : 2'd0;

    always_comb begin
        n = r;
        {rfwe, rfwa, rold, rsx} = '0; rs = R_AGU; rsz = SZ_L;
        {bwe, bn, bfc, biack} = '0; go = 1'b0; go_ret = S_FIN; flt = 1'b0; jmp = 1'b0;
        block = r.lock; wr_clear = 1'b0; nmi_ack = 1'b0;
        tk = 2'd0; {cclear, centry, dclear, dentry} = '0;
        md_start = 1'b0; ex = 1'b0; stall = 1'b0; starved = 1'b0; srv = '0; load = 1'b0; dl = '0;
        xs = X_DB; ys = Y_0; zs = Z_K; k = '0; as = AB_AGU; ws = W_RES; es = EA_KEEP; mss = M_KEEP; m2s = M2_KEEP;
        xis = XI_KEEP; js = J_BR; xps = XP_KEEP; fas = FA_KEEP; fds = FD_KEEP;
        {ac_we, ptest} = '0; cir = '0;
        {ext_we, ext_m, bf0, bfo_m, bfo_rq, bf2, bf4, vbr_we, caar_we, ipc_we, ipc_m} = '0;

        case (r.st)
        S_START, S_EA0:
            if (r.st == S_START && d.priv && !r.s) begin n.trace = 1'b0; exc(8'd8, 4'd0, XP_IPC); end
            else if (r.st == S_START && d.pre != P_NONE && qn < {1'b0, d.pre}) starved = 1'b1;
            else if (r.st == S_START && is_cp) begin ext_we = d.pre != P_NONE; tk = d.pre; n.st = S_CP0; end
            else if (r.st == S_START && d.pre != P_NONE && !ea_now) begin
                ext_we = 1'b1; tk = d.pre; n.st = S_EA0;
                if (d.cls == C_ALU && d.asel == O_EXT && !(d.op inside {A_BTST, A_BCHG, A_BCLR, A_BSET, A_PACK, A_UNPK}) && !(M68030 && !e_reg) ||
                    M68030 && e_reg && d.cls inside {C_MUL, C_DIV, C_BF})
                    dl = d.pre == P_LONG ? 9'sd4 : 9'sd2;
            end else if (d.eam == E_NONE || reg_op || (d.cls == C_MOVEM && (mm_pre || mm_post))) begin
                ex = 1'b1;
                if (d.cls == C_MOVEM) dl = M68030 && mm_post ? 9'sd4 : 9'sd2;
            end else begin
                if (r.st == S_START) begin ext_we = d.pre != P_NONE; tk = d.pre; end
                case (r.ir[5:3])
                    3'd2, 3'd3: begin
                        cost(9'd4, 9'd2, 9'd2, 9'd3, 9'd2, r.ir[3] ? 9'd5 : 9'd3, r.ir[3] ? 9'd4 : 9'd2, r.ir[3] ? 9'd7 : 9'd4);
                        sum(X_DA, Y_0, inc(d.size, ry)); ea_final(AB_DA);
                        if (r.ir[3]) w_an(ry);
                    end
                    3'd4, 3'd5: begin cost(9'd5, 9'd2, 9'd4, 9'd4, 9'd2, 9'd4, r.ir[3] ? 9'd4 : 9'd2, r.ir[3] ? 9'd6 : 9'd4); n.st = S_EA1; end
                    3'd6: n.st = S_EAX;
                    default:
                        case (ry)
                            3'd0:
                                if (qn != 0) begin
                                    cost(9'd4, 9'd2, 9'd2, 9'd4, 9'd2, 9'd6, 9'd4, 9'd8); tk = 2'd1; sum(X_0, Y_W, '0); ea_final(AB_AGU);
                                end else starved = 1'b1;
                            3'd1:
                                if (qn >= 3'd2) begin
                                    cost(9'd4, 9'd4, 9'd2, 9'd4, 9'd4, 9'd6, 9'd6, 9'd8); tk = 2'd2; sum(X_0, Y_L, '0); ea_final(AB_AGU);
                                end else starved = 1'b1;
                            3'd2: begin cost(9'd5, 9'd2, 9'd4, 9'd4, 9'd2, 9'd4, 9'd4, 9'd6); n.eapc = 1'b1; n.st = S_EA1; end
                            3'd3: begin n.eapc = 1'b1; n.st = S_EAX; end
                            default:                              // immediate
                                if (qn >= (d.size == SZ_L ? 3'd2 : 3'd1)) begin
                                    dl = d.size == SZ_L ? 9'sd4 : 9'sd2;
                                    if (M68030 && d.pre != P_NONE) dl = 9'sd6;           // MUL.L, DIV.L
                                    tk = d.size == SZ_L ? 2'd2 : 2'd1;
                                    mss = d.size == SZ_L ? M_IML : M_IMW;
                                    n.st = S_EXEC;
                                end else starved = 1'b1;
                        endcase
                endcase
            end
        S_EA1:                                                    // -(An), (d16,An), (d16,PC)
            if (r.ir[5:3] == 3'd4) begin
                sum(X_DA, Y_0, -inc(d.size, ry));
                ea_final(AB_AGU); w_an(ry);
            end else if (qn != 0) begin
                tk = 2'd1; sum(r.eapc ? X_PC : X_DA, Y_W, '0); ea_final(AB_AGU);
            end else starved = 1'b1;
        S_EAX:                                                    // extension word with an index
            if (qn != 0) begin
                tk = 2'd1;
                xs = r.eapc ? X_PC : X_DA;
                if (!q0[8]) begin
                    if (r.e2) dl = M68030 ? 9'sd0 : 9'sd2; else cost(9'd7, 9'd4, 9'd6, 9'd6, 9'd4, 9'd8, 9'd6, 9'd10);
                    ys = Y_B; zs = Z_XV; ea_final(AB_AGU);
                end else begin
                    logic [8:0] c;
                    // Written for the 68020; the 68030 has the same steps with its own numbers.
                    if (M68030 && q0[2:0] == 0) c = q0[5:4] == 2'd3 ? 9'd12 : q0[5:4] == 2'd2 && q0[7] ? 9'd8 : 9'd6;
                    else if (M68030) c = (q0[5:4] == 2'd3 ? 9'd16 : q0[5:4] == 2'd2 && (q0[7] || !(q0[6] || q0[2])) ? 9'd12 : 9'd10) +
                                         (r.e2 && q0[1:0] == 2'd3 ? 9'd4 : q0[1] ? 9'd2 : 9'd0);
                    else if (q0[2:0] == 0) c = q0[5:4] == 2'd3 ? 9'd13 : q0[5:4] == 2'd2 && (q0[7] || q0[6]) ? 9'd9 : 9'd7;
                    else c = (q0[5:4] == 2'd3 ? 9'd18 : q0[5:4] == 2'd2 ? 9'd14 : 9'd12) + (q0[1] ? 9'd2 : 9'd0);
                    if (r.e2) dl = !M68030 ? c - 9'd3 : q0[2:0] == 0 ? c - 9'd4 : c - 9'd6;      // MOVE has six
                    else cost(c, c - 9'd1, M68030 ? c : c - 9'd1, c, c, c + 9'd2, c + 9'd2, c + 9'd4);
                    n.fx = q0; xis = q0[6] ? XI_0 : XI_XV; es = EA_AGU; n.st = S_EABD;
                    if (q0[7]) xs = X_0;
                end
            end else starved = 1'b1;
        S_EABD:
            if (qn >= (r.fx[5:4] == 2'd3 ? 3'd2 : r.fx[5:4] == 2'd2 ? 3'd1 : 3'd0)) begin
                tk = r.fx[5] ? {1'b0, 1'b1} + {1'b0, r.fx[4]} : 2'd0;
                xs = X_EA; ys = r.fx[5:4] == 2'd3 ? Y_L : r.fx[5:4] == 2'd2 ? Y_W : Y_0; zs = r.fx[2] ? Z_K : Z_XI;
                if (r.fx[2:0] == 3'd0) ea_final(AB_AGU);
                else rd(AB_AGU, 3'd4, fc_ea, S_EAOD);
            end else starved = 1'b1;
        S_EAOD:
            if (qn >= (r.fx[1:0] == 2'd3 ? 3'd2 : r.fx[1:0] == 2'd2 ? 3'd1 : 3'd0)) begin
                tk = r.fx[1] ? {1'b0, 1'b1} + {1'b0, r.fx[0]} : 2'd0;
                xs = X_M; ys = r.fx[1:0] == 2'd3 ? Y_L : r.fx[1:0] == 2'd2 ? Y_W : Y_0; zs = r.fx[2] ? Z_XI : Z_K;
                n.st = S_EXEC;
                ea_final(AB_AGU);
                if (r.e2) begin mss = M_M2; ws = W_M2; end        // m was the pointer, m2 is the data
            end else starved = 1'b1;
        S_EXEC: ex = 1'b1;

        // Bus cycles that had to wait, and the end of a read.
        S_RDI: begin
            stall = 1'b1; rd(AB_RQ, r.rqn, r.rqfc, r.ret); biack = r.ret == S_INT;
            if (avail || look_hit) n.part = 1'b0;
            if (look_hit) begin go = 1'b0; mss = M_BUS; n.st = r.ret; end
        end
        S_WRI: begin stall = r.budget <= 1; wr(AB_RQ, r.rqn, W_RQ, r.rqfc, r.ret); end
        S_RDW: begin
            stall = d.cls == C_MOVEM ? !M68030 : bextra;          // the 68030's MOVEM has clocks for them
            as = AB_EA;
            // MOVE from memory works out a simple destination during the read.
            if (d.cls == C_MOVE && r.ret == S_EXEC && !r.e2 && r.ir[8:7] != 2'd0 && !r.e2_done && mvd_ok && !mvd_bad &&
                !(bdone && berr)) begin
                n.e2_done = 1'b1; as = mvd_sel(); es = EA_AB; tk = mvd_words;
                if (mvd_inc || mvd_dec) w_an(rx);
            end
            if (bdone) begin
                mss = probing && r.ret == S_MMU ? M_LAST : M_BUS; n.st = r.ret;
                if (berr) begin
                    if (d.cls == C_BKPT && r.ret == S_BKPT) exc(8'd4, 4'd0, XP_IPC);
                    else if (COPROCESSOR && r.ret == S_CSA) cp_line_f();                    // nobody there
                    else if (r.ret == S_INT) begin n.vec = 8'd24; n.st = S_X0; end          // spurious
                    else begin
                        fault(8'd2, {8'h01, r.lock, 1'b1, now_left[1:0], 1'b0, r.rqfc}, FA_BUS, XP_IPC);
                        fds = FD_PART;
                        // A locked instruction runs again as a whole, and so does RTE.
                        if (!(r.ret inside {[S_RTE0:S_RTH]})) resume(r.lock ? S_EXEC : r.ret);
                    end
                end else if (r.ret == S_TM1 && d.op == A_CMP) begin
                    // CMPM reads its second operand without a pause.
                    m2s = M2_BUS; sum(X_DB, Y_0, inc(d.size, rx)); w_an(rx); rd(AB_DB, nb(d.size), fc_data, S_TM2);
                end else if (n.e2_done && r.ret == S_EXEC) begin
                    n.ccr = nccr; wr(as, nb(d.size), W_RES, fc_data, S_FIN);
                end
            end
        end

        S_MVD:                                                    // MOVE's destination address
            if (r.ir[8:6] == 3'd6) begin n.e2 = 1'b1; m2s = M2_M; n.eapc = 1'b0; n.st = S_EAX; end
            else if (mvd_ok) begin
                tk = mvd_words; wr(mvd_sel(), nb(d.size), W_RES, fc_data, S_FIN);
                if (mvd_dec) w_an(rx);
            end else starved = 1'b1;

        S_TM1: begin                                              // second address of a memory pair
            sum(X_DB, Y_0, -inc(d.op == A_PACK || d.op == A_UNPK ? res_size : d.size, rx)); w_an(rx);
            if (d.op == A_PACK || d.op == A_UNPK) wr(AB_AGU, nb(res_size), W_RES, fc_data, S_FIN);
            else begin m2s = M2_M; es = EA_AGU; rd(AB_AGU, nb(d.size), fc_data, S_TM2); end
        end
        S_TM2: begin
            n.ccr = nccr;
            if (d.op == A_CMP) n.st = S_FIN; else wr(AB_EA, nb(d.size), W_RES, fc_data, S_FIN);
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
                        if (!md_long) w_reg({1'b0, rx}, R_HILO);
                        else begin
                            w_reg({1'b0, ext[2:0]}, R_HI);
                            n.pw = 1'b1; n.pwr = {1'b0, ext[14:12]}; n.pws = PW_LO;
                        end
                    end
                end else begin
                    n.ccr[3:0] = {md_lo[31], md_lo == 0, 2'b00};
                    if (!md_long) w_reg({1'b0, rx}, R_LO);
                    else begin
                        w_reg({1'b0, ext[14:12]}, R_LO);
                        if (ext[10]) begin
                            n.pw = 1'b1; n.pwr = {1'b0, ext[2:0]}; n.pws = PW_HI;
                            n.ccr[3:2] = {md_hi[31], md_lo == 0 && md_hi == 0};
                        end else n.ccr[1] = md_hi != (md_signed ? {32{md_lo[31]}} : 32'd0);
                    end
                end
            end

        S_MML: begin                                              // MOVEM to registers
            stall = !M68030;                                      // it has four clocks for each register
            if (r.mmv) begin w_reg(r.mmr, R_M); rsx = 1'b1; rsz = d.size; end
            n.mmv = 1'b0;
            sum(X_EA, Y_0, inc(d.size, 3'd0));
            if (r.mask == 0) n.st = S_MME;
            else begin
                rd(AB_EA, nb(d.size), fc_ea, S_MML);
                if (M68030) dl = 9'sd4;
                n.mmv = 1'b1; n.mmr = mm_reg; n.mask = r.mask & (r.mask - 16'd1); es = EA_AGU;
            end
        end
        S_MMS: begin                                              // MOVEM to memory
            stall = M68030 ? 1'b0 : r.budget <= 1;
            sum(X_EA, Y_0, mm_pre ? -inc(d.size, 3'd0) : inc(d.size, 3'd0));
            if (!M68030 && !stall) ;                              // the first write waits for its clock
            else if (r.mask == 0) n.st = S_MME;
            else begin                                            // xi: the address register less one operand
                wr(mm_pre ? AB_AGU : AB_EA, nb(d.size), mm_pre && mm_reg == {1'b1, ry} ? W_XI : W_DB, fc_data, S_MMS);
                es = EA_AGU; n.mask = r.mask & (r.mask - 16'd1);
                if (M68030) dl = 9'sd2;
            end
        end
        S_MME: begin xs = X_EA; if (mm_pre || mm_post) w_reg({1'b1, ry}, R_AGU); n.st = S_FIN; end

        S_MPR: begin                                              // MOVEP, reading; ea is the last address
            m2s = M2_SHIFT; sum(X_EA, Y_0, 11'sd2);
            if (r.cnt[1:0] == 0) begin
                n.pw = 1'b1; n.pwr = {1'b0, rx}; n.pws = PW_M2; n.st = S_FIN;
            end else begin
                rd(AB_AGU, 3'd1, fc_data, S_MPR); es = EA_AGU; n.cnt = r.cnt - 10'd1;
            end
        end
        S_MPW: begin
            wr(AB_EA, 3'd1, W_RES, fc_data, r.cnt[1:0] == 0 ? S_FIN : S_MPW);
            sum(X_EA, Y_0, 11'sd2); es = EA_AGU; n.cnt = r.cnt - 10'd1;
        end

        S_RTR: begin n.ccr = m[4:0]; n.cnt = 10'd6; k = 11'sd2; rd(AB_AGU, 3'd4, fc_data, S_RTS); end
        S_RTS: begin
            sum(X_DB, d.cls == C_RTD ? Y_EXT : Y_0, {8'd0, r.cnt[2:0]});
            w_reg(4'd15, R_AGU); n.st = S_FIN; jump(J_M);
        end
        S_LINK: begin sum(X_M2, Y_EXT, '0); w_reg(4'd15, R_AGU); n.st = S_FIN; end
        S_UNLK: begin w_reg({1'b1, ry}, R_M); n.st = S_FIN; end

        S_CK1: begin
            m2s = M2_M; sum(X_EA, Y_0, inc(d.size, 3'd0)); rd(AB_AGU, nb(d.size), fc_ea, S_CK2);
        end
        S_CK2: begin                                              // CMP2, CHK2: m2 to m
            logic [31:0] lo, hi, v, t;
            size_t cs;
            cs = ext[15] ? SZ_L : d.size;
            lo = ext[15] ? sxs(m2, d.size) : m2; hi = ext[15] ? sxs(m, d.size) : m;
            v = merge('0, db - lo, cs); t = merge('0, hi - lo, cs);
            n.ccr[2] = v == 0 || v == t; n.ccr[0] = v > t;
            n.st = S_FIN;
            if (n.ccr[0] && ext[11]) exc(8'd6, 4'd2, XP_PC);
        end

        S_CAS1: begin
            n.ccr = {r.ccr[4], nccr[3:0]};
            if (nccr[2]) wr(AB_EA, nb(d.size), W_DX, fc_data, S_FIN);
            else begin w_part({1'b0, ext[2:0]}, R_M, d.size, 1'b0); n.st = S_FIN; if (M68030) dl = -9'sd2; end
        end
        // CAS2: m2 and m are the two operands. Both compares must hold.
        S_C2A: begin m2s = M2_M; rd(AB_DX, nb(d.size), fc_data, S_C2C); end
        S_C2C: begin
            n.ccr = {r.ccr[4], nccr[3:0]}; n.st = S_C2B;
            if (!nccr[2]) begin w_part({1'b0, ext[18:16]}, R_M2, d.size, 1'b0); n.cnt = 10'd1; n.st = S_C2W; end
        end
        S_C2B: begin
            n.ccr = {r.ccr[4], nccr[3:0]}; n.st = S_C2D;
            if (!nccr[2]) begin n.cnt = 10'd1; n.st = S_C2W; end
        end
        S_C2D: wr(AB_DX, nb(d.size), W_DA, fc_data, S_C2W);
        S_C2W:
            if (r.cnt[0]) begin w_part({1'b0, ext[2:0]}, R_M, d.size, 1'b0); n.st = S_FIN; end
            else wr(AB_DX, nb(d.size), W_DA, fc_data, S_FIN);

        S_TAS1: begin n.ccr = nccr; wr(AB_EA, 3'd1, W_RES, fc_data, S_FIN); end

        S_BF0: begin                                              // offset, width and place
            n.bfw = ext[5] ? {dx[4:0] == 0, dx[4:0]} : {ext[4:0] == 0, ext[4:0]};
            bf0 = 1'b1; sum(X_EA, Y_BFO, '0);
            if (bf_dn) begin m2s = M2_RES; n.st = S_BF4; end
            else begin es = EA_AGU; n.st = S_BF1; end
        end
        S_BF1: begin
            rd(AB_EA, bf_n4, fc_ea, S_BF2);
            if (bf_5)                                             // a fifth byte takes longer
                case (bf_op)
                    3'd0:       dl = 9'sd4;
                    3'd1, 3'd3: dl = M68030 ? 9'sd6 : 9'sd5;
                    3'd7:       dl = 9'sd6;
                    3'd5:       dl = M68030 ? 9'sd6 : 9'sd8;
                    default:    dl = 9'sd8;
                endcase
        end
        S_BF2: begin
            bf2 = 1'b1; m2s = M2_BF; n.cnt = 10'd1; sum(X_EA, Y_0, 11'sd4);
            if (bf_5 && !r.cnt[0]) rd(AB_AGU, 3'd1, fc_ea, S_BF2);
            else n.st = S_BF4;
        end
        S_BF4: begin
            n.st = S_FIN; n.ccr[3:0] = {m2[31], bf_in == 0, 2'b00};
            sum(X_BFO, Y_0, {5'd0, bf_lz});
            case (bf_op)
                3'd0: ;
                3'd1, 3'd3: w_reg({1'b0, ext[14:12]}, R_RES);
                3'd5: w_reg({1'b0, ext[14:12]}, R_AGU);
                default: begin
                    if (bf_op == 3'd7) n.ccr[3:2] = {res[31], (res & bf_mask) == 0};
                    bf4 = 1'b1; mss = M_BF; n.st = S_BF5;
                end
            endcase
        end
        S_BF5:
            if (bf_dn) begin w_reg({1'b0, ry}, R_RES); n.st = S_FIN; end
            else wr(AB_EA, bf_n4, W_BF, fc_data, bf_5 ? S_BF6 : S_FIN);
        S_BF6: begin sum(X_EA, Y_0, 11'sd4); wr(AB_AGU, 3'd1, W_BF, fc_data, S_FIN); end

        S_MVS: begin w_part(ext[15:12], R_M, d.size, 1'b0); rsx = ext[15]; n.st = S_FIN; end

        S_MMU:
            if (!MMU) begin ac_we = 1'b1; n.st = S_FIN; end
            else if (probe_op) begin
                if (ext[15] && ext[8]) w_reg({1'b1, ext[7:5]}, R_M);
                n.st = S_FIN;
            end else if (mmu_wide && !r.cnt[0]) begin
                m2s = M2_M; n.cnt = 10'd1; k = 11'sd4; xs = X_EA; rd(AB_AGU, 3'd4, fc_data, S_MMU);
            end else if (mmu_busy) stall = 1'b1;                  // a prefetch searches the tables
            else begin
                ac_we = 1'b1; n.st = S_FIN;
                if (mmu_bad) exc(8'd56, 4'd2, XP_PC);
            end
        S_MMW: begin k = 11'sd4; xs = X_EA; wr(AB_AGU, 3'd4, W_AC, fc_data, S_FIN); end
        S_STOP: if (r.trace || int_due) n.st = S_FIN;
        S_RSTI: begin n.cnt = r.cnt - 10'd1; if (r.cnt == 0) n.st = S_FIN; end
        S_BKPT: begin n.ir = m[15:0]; n.d = dec; load = 1'b1; n.st = S_START; end

        // RTE. ------------------------------------------------------------------------------
        S_RTE0: rd(AB_DB, 3'd2, fc_data, S_RTE1);
        S_RTE1: begin m2s = M2_M; n.srs = m[15:0]; k = 11'sd6; rd(AB_AGU, 3'd2, fc_data, S_RTE2); end
        S_RTE2: begin
            n.fmt = m[15:12];
            case (m[15:12])
                4'h1: begin k = 11'sd8; w_reg(4'd15, R_AGU); set_sr(m2[15:0]); n.st = S_RTE0; end
                4'h0, 4'h2, 4'h9: begin
                    k = COPROCESSOR && m[15:12] == 4'h9 ? 11'sd16 : 11'sd2;
                    rd(AB_AGU, 3'd4, fc_data, COPROCESSOR && m[15:12] == 4'h9 ? S_RT90 : S_RTE3);
                end
                4'hA, 4'hB: begin k = 11'sd10; rd(AB_AGU, 3'd2, fc_data, S_RTB0); end
                default: begin n.trace = 1'b0; exc(8'd14, 4'd0, XP_IPC); end
            endcase
        end
        S_RTE3: begin
            k = r.fmt == 4'h0 ? 11'sd8 : r.fmt == 4'h2 ? 11'sd12 : r.fmt == 4'h9 ? 11'sd20 : r.fmt == 4'hA ? 11'sd32 : 11'sd92;
            w_reg(4'd15, R_AGU); set_sr(m2[15:0]); n.st = S_FIN; jump(J_M);
        end
        S_RTB0: begin
            n.ssw = m[15:0]; {n.c_we, n.c_wait, n.c_on} = '0;
            if (r.fmt == 4'hB) begin k = 11'sd54; rd(AB_AGU, 3'd2, fc_data, S_RTV); end
            else if (m[8] && !m[6]) begin k = 11'sd16; rd(AB_AGU, 3'd4, fc_data, S_RTB1); end   // a write runs again
            else begin k = 11'sd2; rd(AB_AGU, 3'd4, fc_data, S_RTE3); end
        end
        S_RTV: begin                                              // the frame's version, and what kind it is
            {n.c_we, n.c_wait, n.c_on} = m[2:0];
            if (m[15:12] != VERSION) begin n.trace = 1'b0; exc(8'd14, 4'd0, XP_IPC); end
            else if (r.ssw[8] && !r.ssw[6]) begin k = 11'sd16; rd(AB_AGU, 3'd4, fc_data, S_RTB1); end
            else n.st = S_RTB3;
        end
        S_RTB1: begin es = EA_M; k = 11'sd24; rd(AB_AGU, 3'd4, fc_data, S_RTB2); end
        S_RTB2: wr(AB_EA, rqleft, W_RES, r.ssw[2:0], S_RTB3);
        S_RTB3: begin
            n.cnt = '0; k = r.c_on ? 11'sd52 : 11'sd2;
            rd(AB_AGU, 3'd4, fc_data, r.c_on ? S_RTC : S_RTE3);
        end

        // The instruction in the frame goes on. Its state comes back a long word at a time; frame holds
        // the other side of this. Until S_RTH a bus error starts RTE again.
        S_RTC: begin
            n.cnt = r.cnt + 10'd1;
            case (r.cnt[3:0])
                4'd0: begin
                    n.c_st = state_t'(m[31:25]);
                    {n.c_cnt[2:0], n.eapc, n.e2, n.e2_done, n.c_trace, n.trace_flow, n.mmv} = m[24:16];
                    n.c_cnt[9:3] = COPROCESSOR ? m[9:3] : '0;
                    k = 11'sd20;
                end
                4'd1: begin {n.fx, n.ir} = m; n.d = dec; k = 11'sd56; end
                4'd2: begin jump(J_M); k = 11'sd64; end
                4'd3: begin
                    {n.mask, n.flow, n.mmr, n.bfw} = m[31:5];
                    if (r.c_wait) n.ssw = {8'h01, 1'b0, !r.c_we, m[4:3], 1'b0, m[2:0]};
                    k = 11'sd40;
                end
                4'd4: begin xis = XI_M; bfo_m = 1'b1; k = 11'sd28; end
                4'd5: begin ext_m = 1'b1; k = 11'sd60; end
                4'd6: begin bf2 = 1'b1; k = 11'sd32; end
                4'd7: begin m2s = M2_M; k = r.c_wait ? 11'sd72 : 11'sd24; end
                4'd8: begin fds = FD_M; k = 11'sd48; end
                default: begin es = EA_M; k = r.c_wait ? 11'sd68 : 11'sd16; end
            endcase
            rd(AB_AGU, 3'd4, fc_data, r.cnt[3:0] == 4'd9 ? S_RTF : S_RTC);
        end
        // A read goes on with the bytes that it lacked: from their address, or, if the handler has
        // cleared DF, from the data input buffer of the frame, where they stand at the right.
        S_RTF: begin
            if (r.ssw[8]) xs = X_M; else k = 11'sd48 - {8'd0, rqleft};
            fas = FA_AGU; n.st = S_RTG;
        end
        S_RTG: begin n.cnt = 10'd7; k = 11'sd2; rd(AB_AGU, 3'd4, fc_data, S_RTH); end
        S_RTH: begin
            ipc_m = 1'b1; mss = M_FD; n.cnt = r.c_cnt; n.trace = r.c_trace;
            k = 11'sd92; w_reg(4'd15, R_AGU); set_sr(r.srs);
            if (r.c_wait && !r.ssw[6]) wr(AB_FA, rqleft, W_FR, r.ssw[2:0], r.c_st);    // fd is in frame 7
            else if (!r.ssw[6]) n.st = r.c_st;                         // it lacked a word of the program
            else if (r.ssw[7]) n.st = r.ssw[8] ? r.c_st : S_FIN;  // locked: again, or the handler did it all
            else begin rd(AB_FA, rqleft, r.ssw[8] ? r.ssw[2:0] : fc_data, r.c_st); n.part = !avail && !r.c_wait; end
        end

        // Exceptions. ---------------------------------------------------------------------------
        S_INT: begin n.vec = autovec ? {5'd3, r.lvl} : m[7:0]; n.st = S_X0; end
        S_X0: begin
            n.srs = sr; {n.t1, n.t0} = 2'b00; n.s = 1'b1; n.st = S_X1;
            if (r.intr) n.im = r.lvl;
        end
        S_X1: begin
            k = r.fmt == 4'hB ? -11'sd92 : mid ? -11'sd20 : r.fmt == 4'h2 ? -11'sd12 : -11'sd8;
            w_reg(4'd15, R_AGU); n.cnt = '0; n.st = S_X2;
        end
        S_X2: begin                                               // the data is in frame, below
            n.cnt = r.cnt + 10'd1;
            case (r.cnt[5:0])
                6'd0: begin k = 11'sd6; wr(AB_AGU, 3'd2, W_FR, fc_data, S_X2); end
                6'd1: begin k = 11'sd2; wr(AB_AGU, 3'd4, W_FR, fc_data, S_X2); end
                6'd2: wr(AB_AGU, 3'd2, W_FR, fc_data, r.fmt[1] || mid ? S_X2 : S_X3);
                default: begin
                    k = {3'd0, r.cnt[5:0], 2'b00} - 11'sd4;
                    wr(AB_AGU, 3'd4, W_FR, fc_data, r.fmt == 4'h2 || (mid && r.cnt[5:0] == 6'd5) || r.cnt[5:0] == 6'd23 ? S_X3 : S_X2);
                end
            endcase
        end
        S_X3:
            if (r.intr && r.ms) begin                             // throwaway frame on the interrupt stack
                n.srs = sr; n.ms = 1'b0; n.fmt = 4'h1; n.st = S_X1;
            end else n.st = S_X4;
        S_X4: begin sum(X_VBR, Y_0, {1'b0, r.vec, 2'b00}); rd(AB_AGU, 3'd4, fc_data, S_X5); end
        S_X5: begin n.intr = 1'b0; n.st = S_FIN; jump(J_M); n.flow = 1'b0; end
        S_RES0: begin sum(X_0, Y_0, '0); rd(AB_AGU, 3'd4, 3'd6, S_RES1); end
        S_RES1: begin w_reg(4'd15, R_M); sum(X_0, Y_0, 11'sd4); rd(AB_AGU, 3'd4, 3'd6, S_X5); end
        S_HALT: ;

        S_FIN: begin
            n.lock = 1'b0; block = 1'b0;
            if (r.pw) w_part(r.pwr, r.pws == PW_LO ? R_LO : r.pws == PW_HI ? R_HI : R_M2, d.cls == C_MOVEP ? d.size : SZ_L, 1'b0);
            n.pw = 1'b0;
            if (wr_fault) begin
                late_write(XP_PC);
            end else if (r.budget <= (tail && !dec.head ? 9'sd0 : 9'sd1)) begin
                n.g0 = 1'b0; n.late = 1'b0;
                if (r.trace || (r.flow && r.trace_flow)) begin {n.trace, n.flow} = '0; exc(8'd9, 4'd2, XP_PC); end
                else if (int_due) interrupt(4'd0);
                else if (qn != 0) begin
                    n.ir = q0; n.d = dec; ipc_we = 1'b1; tk = 2'd1; n.st = S_START; load = 1'b1;
                    n.trace = r.t1; n.trace_flow = r.t0; n.flow = 1'b0;
                    {n.eapc, n.e2, n.e2_done, n.mmv} = '0; n.cnt = '0;
                end
            end
        end
        default: if (COPROCESSOR) case (r.st)
            // Coprocessors. ------------------------------------------------------------------------
            S_CP0:
                case (r.ir[8:6])
                    3'd0:    begin srv = ext[15:0]; cp_wr(5'h0A, 3'd2, W_SR, S_CPI); end
                    3'd1:    begin srv = ext[15:0]; cp_wr(5'h0E, 3'd2, W_SR, S_CPI); end
                    3'd4:    cp_rd(5'h04, 3'd2, S_CSA);
                    3'd5:    cp_ea();
                    default: begin srv = r.ir; cp_wr(5'h0E, 3'd2, W_SR, S_CPI); end
                endcase
            // S_CPJ is S_CPR for the first response: its read finds out if there is a coprocessor.
            S_CPI: cp_rd(5'h00, 3'd2, S_CPJ);
            S_CPQ: cp_rd(5'h00, 3'd2, S_CPR);
            S_CPJ, S_CPR: begin ext_m = 1'b1; n.st = S_CPD; if (m[14]) cp_wr(5'h18, 3'd4, W_IPC, S_CPD); end
            S_CPD: begin                                              // what the primitive asks for
                n.st = S_CPN; n.cnt = {2'd0, cp_len};
                if (cp_cond && !prim[15] && prim[13:9] != 5'b00100 && prim[12:10] != 3'b111) cp_violation();
                else casez (prim[13:8])
                    6'b00100?:                                        // null
                        if (prim[15] || (cp_gen && cp_more && !prim[1])) begin
                            n.st = S_CPQ;
                            if (prim[8] && int_due) begin interrupt(4'd9); cp_mid(); end
                        end else if (cp_gen) n.st = S_FIN;
                        else if (r.ir[7]) begin                       // cpBcc
                            if (qn < {1'b0, br_len}) begin starved = 1'b1; n.st = r.st; end
                            else begin tk = br_len; n.st = S_FIN; if (prim[0]) jump(J_BR); end
                        end else if (r.ir[5:3] == 3'd1) begin         // cpDBcc
                            if (qn == 0) begin starved = 1'b1; n.st = r.st; end
                            else begin
                                tk = 2'd1; n.st = S_FIN;
                                if (!prim[0]) begin
                                    sum(X_DA, Y_0, -11'sd1); w_part({1'b0, ry}, R_AGU, SZ_W, 1'b1);
                                    if (da[15:0] != 0) jump(J_BR);
                                end
                            end
                        end else if (cp_m7 && ry[2:1] != 2'd0) begin  // cpTRAPcc
                            if (qn < (ry[2] ? 3'd0 : ry[0] ? 3'd2 : 3'd1)) begin starved = 1'b1; n.st = r.st; end
                            else begin tk = ry[2] ? 2'd0 : ry[0] ? 2'd2 : 2'd1; n.st = prim[0] ? S_CPV : S_FIN; end
                        end else if (e_reg) begin                     // cpScc
                            srv = {16{prim[0]}}; w_part({1'b0, ry}, R_SR, SZ_B, 1'b1); n.st = S_FIN;
                        end else cp_ea();
                    6'b100100: begin mss = M_IPC; n.st = S_CPB; end   // busy: the instruction starts again
                    6'b000100: if (r.s) n.st = S_CPQ; else cp_abort();                          // supervisor check
                    6'b000111: begin srv = r.ir; cp_wr(5'h08, 3'd2, W_SR, S_CPN); end          // operation word
                    6'b001111: if (cp_len[0]) cp_violation(); else n.st = S_CPS;               // from the instruction stream
                    6'b001010:                                        // evaluate and transfer the address
                        if (!cp_gen) cp_violation();
                        else if (!cp_ctl || cp_pcr) cp_abort();
                        else cp_ea();
                    6'b?10???:                                        // evaluate the address and transfer data
                        if (!cp_gen) cp_violation();
                        else if (!cp_fits || (!prim[10] && !cp_alt)) cp_abort();
                        else if ((prim[13] && !cp_alt) || (e_reg && !cp_short) || (cp_imm && cp_len[0] && cp_len != 8'd1)) cp_violation();
                        else if (cp_imm) n.st = S_CPS;
                        else if (!e_reg) cp_ea();
                        else if (prim[13]) cp_rd(5'h10, cp_len[2:0], S_CPH);
                        else cp_wr(5'h10, cp_len[2:0], W_DB, S_CPN);
                    6'b100000:                                        // write to the address evaluated before
                        if (!cp_gen) cp_violation();
                        else begin sum(X_0, Y_0, '0); zs = Z_XI; es = EA_AGU; n.eapc = 1'b0; n.st = S_CPL; end
                    6'b?00101: cp_rd(5'h1C, 3'd4, S_CPT);             // take the address and transfer data
                    6'b?01110:                                        // top of the stack
                        if (!cp_short) cp_violation();
                        else begin
                            sum(X_DB, Y_0, prim[13] ? -{8'd0, cp_len[2:1], 1'b0} : {8'd0, cp_len[2:1], 1'b0});
                            if (cp_len[0]) k = prim[13] ? -11'sd2 : 11'sd2;
                            w_reg(4'd15, R_AGU); as = prim[13] ? AB_AGU : AB_DB; es = EA_AB; n.eapc = 1'b0; n.st = S_CPL;
                        end
                    6'b?01100:                                        // one register
                        if (prim[13]) cp_rd(5'h10, 3'd4, S_CPH); else cp_wr(5'h10, 3'd4, W_DB, S_CPN);
                    6'b?01101: cp_rd(5'h14, 3'd2, S_CPC);             // a control register
                    6'b?00110: cp_rd(5'h14, 3'd2, S_CPK);             // several registers
                    6'b?00001:                                        // several registers of the coprocessor
                        if (!cp_gen || cp_len[0]) cp_violation();
                        else if (prim[13] ? !(cp_ctl && !cp_pcr) && r.ir[5:3] != 3'd4 : !cp_ctl && r.ir[5:3] != 3'd3) cp_abort();
                        else cp_ea();
                    6'b?0001?:                                        // status register, and the scanPC
                        if (!cp_gen) cp_violation();
                        else if (prim[13]) cp_rd(5'h10, 3'd2, S_CPW);
                        else if (prim[8]) cp_wr(5'h18, 3'd4, W_PC, S_CPU);
                        else n.st = S_CPU;
                    6'b011100, 6'b011101, 6'b011110: begin srv = 16'd2; cp_wr(5'h02, 3'd2, W_SR, S_CPX); end    // take an exception
                    default: cp_violation();
                endcase
            end
            S_CPN: n.st = prim[15] || (cp_gen && cp_more) ? S_CPQ : S_FIN;
            S_CPA: begin n.trace = 1'b0; exc(r.ir[8] ? 8'd14 : prim[13:8] == 6'h04 ? 8'd8 : 8'd11, 4'd0, XP_IPC); end
            S_CPX:
                case (prim[9:8])
                    2'd0:    begin exc(prim[7:0], 4'd0, XP_IPC); n.trace = 1'b0; end
                    2'd1:    begin exc(prim[7:0], 4'd9, XP_PC); cp_mid(); end
                    default: exc(prim[7:0], 4'd2, XP_PC);
                endcase
            S_CPB: begin n.st = S_FIN; jump(J_M); {n.trace, n.trace_flow, n.flow} = '0; end
            S_CPV: exc(8'd7, 4'd2, XP_PC);
            S_CPE: begin                                              // the address is in ea
                xs = X_EA; xis = XI_AGU;
                if (cp_cond) begin srv = {16{prim[0]}}; wr(AB_EA, 3'd1, W_SR, fc_data, S_FIN); end
                else if (cp_rest) rd(AB_EA, 3'd2, fc_ea, S_CRA);
                else if (cp_save) begin
                    srv = prim; n.cnt = prim[15:8] == 8'd0 ? 10'd0 : {2'd0, cp_len};
                    wr(AB_EA, 3'd2, W_SR, fc_data, S_CSC);
                end else if (prim[12:8] == 5'h0A) cp_wr(5'h1C, 3'd4, W_EA, S_CPN);
                else if (cp_regs) cp_rd(5'h14, 3'd2, S_CPZ);
                else n.st = S_CPL;
            end
            // Up to four bytes at a time between ea and the operand register.
            S_CPL:
                if (r.cnt == 0) n.st = cp_rest ? S_FIN : cp_regs ? S_CPZ2 : S_CPN;
                else if (cp_from) cp_rd(5'h10, cp_part, S_CPM);
                else rd(AB_EA, cp_part, fc_ea, S_CPM);
            S_CPM: begin
                sum(X_EA, Y_0, {8'd0, cp_part}); es = EA_AGU; n.cnt = r.cnt - {7'd0, cp_part};
                if (cp_from) wr(AB_EA, cp_part, W_RES, fc_data, S_CPL); else cp_wr(5'h10, cp_part, W_RES, S_CPL);
            end
            S_CPS:                                                    // words of the program
                if (r.cnt == 0) n.st = S_CPN;
                else if (qn < (r.cnt[7:2] != 0 ? 3'd2 : 3'd1)) starved = 1'b1;
                else begin
                    tk = r.cnt[7:2] != 0 ? 2'd2 : 2'd1; mss = r.cnt[7:2] != 0 ? M_IML : M_IMW; n.st = S_CPG;
                end
            S_CPG: begin cp_wr(5'h10, cp_part, W_RES, S_CPS); n.cnt = r.cnt - {7'd0, cp_part}; end
            S_CPT: begin es = EA_M; n.eapc = 1'b0; n.st = S_CPL; end
            S_CPH: begin                                              // one register from the coprocessor
                if (prim[12:8] == 5'h0C) w_reg(prim[3:0], R_M);
                else begin w_part({r.ir[3], ry}, R_M, cp_size, 1'b0); rsx = r.ir[3]; end
                n.st = S_CPN;
            end
            S_CPC: begin                                              // a control register; its number is in m
                m2s = M2_M;
                srv = m[1] ? {2'b00, r.cacr} : {13'd0, m[0] ? r.dfc : r.sfc};
                xs = m[0] ? X_VBR : X_CAAR;
                if (!(m[11:0] inside {12'h000, 12'h001, 12'h002, 12'h800, 12'h801, 12'h802, 12'h803, 12'h804})) cp_violation();
                else if (prim[13]) cp_rd(5'h10, 3'd4, S_CPF);
                else cp_wr(5'h10, 3'd4, !m[11] ? W_SR : m[2:0] == 3'd1 || m[2:0] == 3'd2 ? W_AGU : W_DB, S_CPN);
            end
            S_CPF: begin
                n.st = S_CPN; rs = R_M;
                case ({m2[11], m2[2:0]})
                    4'h0: n.sfc = m[2:0];
                    4'h1: n.dfc = m[2:0];
                    4'h2: begin
                        n.cacr = m[13:0] & (M68030 ? 14'h3313 : 14'h0003);
                        centry = m[2]; cclear = m[3]; dentry = m[10]; dclear = m[11];
                    end
                    4'h9: vbr_we = 1'b1;
                    4'hA: caar_we = 1'b1;
                    default: begin rfwe = 1'b1; rfwa = m2[2:0] == 3'd0 ? P_USP : m2[2:0] == 3'd3 ? P_MSP : P_ISP; end
                endcase
            end
            S_CPU: begin srv = sr; cp_wr(5'h10, 3'd2, W_SR, S_CPN); end
            S_CPW:
                if (prim[8]) begin m2s = M2_M; cp_rd(5'h18, 3'd4, S_CPY); end
                else begin set_sr(m[15:0]); n.st = S_CPN; jump(J_PC); end
            S_CPY: begin set_sr(m2[15:0]); n.st = S_CPN; jump(J_M); end
            S_CPK: begin n.mask = m[15:0]; n.st = S_CPO; end
            S_CPO:
                if (r.mask == 0) n.st = S_CPN;
                else begin
                    n.mask = r.mask & (r.mask - 16'd1); n.mmr = mm_bit;
                    if (prim[13]) cp_rd(5'h10, 3'd4, S_CPP); else cp_wr(5'h10, 3'd4, W_DB, S_CPO);
                end
            S_CPP: begin w_reg(r.mmr, R_M); n.st = S_CPO; end
            S_CPZ: begin n.mask = m[15:0]; n.st = S_CPZ2; end         // only the number of ones counts
            S_CPZ2:
                if (r.mask == 0) n.st = S_CPN;
                else begin
                    n.mask = r.mask & (r.mask - 16'd1); n.cnt = {2'd0, cp_len}; n.st = S_CPL;
                    sum(X_DA, Y_0, r.ir[5:3] == 3'd4 ? -cp_an : cp_an);
                    if (r.ir[5:3] == 3'd3 || r.ir[5:3] == 3'd4) w_an(ry);
                    if (r.ir[5:3] == 3'd4) es = EA_AGU;
                end

            S_CSA: begin ext_m = 1'b1; n.st = S_CSB; end              // cpSAVE: the format word
            S_CSB:
                if (prim[15:8] == 8'd1) begin mss = M_IPC; n.st = S_CPB; end     // not ready: again, after interrupts
                else if (cp_invalid(prim)) cp_abort();
                else cp_ea();
            S_CSC: if (r.cnt == 0) n.st = S_FIN; else cp_rd(5'h10, 3'd4, S_CSD);         // the last long word comes first
            S_CSD: begin
                sum(X_EA, Y_0, {1'b0, r.cnt}); wr(AB_AGU, 3'd4, W_RES, fc_data, S_CSC); n.cnt = r.cnt - 10'd4;
            end
            S_CRA: begin ext_m = 1'b1; cp_wr(5'h06, 3'd2, W_RES, S_CRB); end             // cpRESTORE
            S_CRB: cp_rd(5'h06, 3'd2, S_CRC);
            S_CRC:
                if (m[15:8] == 8'd1) n.st = S_CRB;
                else if (cp_invalid(m[15:0]) || cp_invalid(prim)) cp_abort();
                else begin
                    sum(X_DA, Y_0, cp_frame); if (r.ir[5:3] == 3'd3) w_an(ry);
                    n.cnt = prim[15:8] == 8'd0 || m[15:8] == 8'd0 ? 10'd0 : {2'd0, cp_len}; n.st = S_CRD;
                end
            S_CRD: begin sum(X_EA, Y_0, 11'sd4); es = EA_AGU; n.st = S_CPL; end
            // A coprocessor instruction goes on: it reads the response again. The PC comes last, for a bus error
            // starts RTE again.
            S_RT90: begin xis = XI_M; k = 11'sd12; rd(AB_AGU, 3'd4, fc_data, S_RT91); end
            S_RT91: begin
                {n.c_trace, n.trace_flow, n.cnt[0], n.ir} = m[18:0]; n.d = dec;
                sum(X_M2, Y_0, '0); n.st = S_RT92;
            end
            S_RT92:
                if (!r.cnt[1]) begin n.cnt[1] = 1'b1; k = 11'sd2; rd(AB_AGU, 3'd4, fc_data, S_RT92); end
                else begin jump(J_M); k = 11'sd8; rd(AB_AGU, 3'd4, fc_data, S_RT93); end
            S_RT93: begin
                ipc_m = 1'b1; n.trace = r.c_trace; n.flow = r.cnt[0];
                k = 11'sd20; w_reg(4'd15, R_AGU); set_sr(r.srs); n.st = is_cp ? S_CPQ : S_FIN;
            end
            default: n.st = S_HALT;
            endcase
            else n.st = S_HALT;
        endcase

        // Execution. --------------------------------------------------------------------------------
        if (ex) begin
            n.st = S_FIN;
            case (d.cls)
            C_ALU: begin
                n.ccr = nccr;
                // Shifts by more than the size of the operand.
                if (M68030 && d.asel == O_COUNT && r.ir[5] && d.op inside {A_LSL, A_LSR, A_ASR} && db[5:0] > {nb(d.size), 3'b000})
                    dl = d.op == A_ASR ? 9'sd4 : 9'sd2;
                case (d.dst)
                    D_X:  w_part({1'b0, rx}, R_RES, res_size, 1'b0);
                    D_XA: w_reg({1'b1, rx}, R_RES);
                    D_E:
                        if (reg_op) w_part(e_name, R_RES, res_size, 1'b1);
                        else wr(AB_EA, nb(d.size), W_RES, fc_data, S_FIN);
                    default: ;
                endcase
            end
            C_MOVE: begin
                if (first) mss = M_DA;
                if (r.ir[8:6] == 3'd1) begin w_part({1'b1, rx}, R_RES, d.size, 1'b0); rsx = 1'b1; end
                else begin
                    n.ccr = nccr;
                    if (r.ir[8:6] == 3'd0) w_part({1'b0, rx}, R_RES, d.size, 1'b0);
                    else if (r.ir[8:7] == 2'd1) begin
                        wr(mvd_sel(), nb(d.size), W_RES, fc_data, S_FIN);
                        if (mvd_inc) w_an(rx);
                    end else n.st = S_MVD;
                end
            end
            C_TWOMEM: begin
                sum(X_DA, Y_0, d.op == A_CMP ? inc(d.size, ry) : -inc(d.size, ry)); w_an(ry);
                rd(d.op == A_CMP ? AB_DA : AB_AGU, nb(d.size), fc_data, S_TM1);
            end
            C_MUL, C_DIV:
                if (md_div && md_b == 0) exc(8'd5, 4'd2, XP_PC);
                else begin
                    md_start = 1'b1; n.st = S_MD;
                    if (md_div && md_long && md_signed) dl = 9'sd12;
                end
            C_MOVEM: begin
                n.mask = ext[15:0]; if (mm_pre || mm_post) es = EA_DA;
                sum(X_DA, Y_0, -inc(d.size, 3'd0)); xis = XI_AGU;
                n.st = r.ir[10] ? S_MML : S_MMS;
            end
            C_MOVEP: begin
                sum(X_DA, Y_EXT, '0); es = EA_AGU; n.cnt = d.size == SZ_L ? 10'd3 : 10'd1;
                if (r.ir[7]) n.st = S_MPW;
                else rd(AB_AGU, 3'd1, fc_data, S_MPR);
            end
            C_LEA: begin xs = X_EA; w_reg({1'b1, rx}, R_AGU); end
            C_PEA: begin k = -11'sd4; wr(AB_AGU, 3'd4, W_EA, fc_data, S_FIN); w_reg(4'd15, R_AGU); end
            C_JMP: jump(J_EA);
            C_JSR: begin k = -11'sd4; wr(AB_AGU, 3'd4, W_PC, fc_data, S_FIN); w_reg(4'd15, R_AGU); jump(J_EA); end
            C_BCC, C_BSR:
                if (qn < {1'b0, br_len}) begin
                    starved = 1'b1; n.st = r.st;
                end else begin
                    tk = br_len;
                    if (d.cls == C_BSR) begin
                        k = -11'sd4; wr(AB_AGU, 3'd4, W_PC, fc_data, S_FIN); w_reg(4'd15, R_AGU); jump(J_BR);
                    end else if (cond) jump(J_BR);
                    else if (br_len == 0) dl = -9'sd2;
                end
            C_DBCC:
                if (qn == 0) begin starved = 1'b1; n.st = r.st; end
                else begin
                    tk = 2'd1;
                    if (!cond) begin
                        sum(X_DA, Y_0, -11'sd1); w_part({1'b0, ry}, R_AGU, SZ_W, 1'b1);
                        if (da[15:0] != 0) jump(J_BR); else dl = 9'sd4;
                    end
                end
            C_RTS, C_RTD: begin n.cnt = 10'd4; rd(AB_DB, 3'd4, fc_data, S_RTS); end
            C_RTR: rd(AB_DB, 3'd2, fc_data, S_RTR);
            C_RTE: n.st = S_RTE0;
            C_LINK: begin
                k = -11'sd4; m2s = M2_AGU;
                wr(AB_AGU, 3'd4, ry == 3'd7 ? W_AGU : W_DA, fc_data, S_LINK);
                w_reg({1'b1, ry}, R_AGU);
            end
            C_UNLK: begin sum(X_DA, Y_0, 11'sd4); rd(AB_DA, 3'd4, fc_data, S_UNLK); w_an(3'd7); end
            C_EXG: begin
                xs = X_DA; w_reg({r.ir[7:6] == 2'd1 && r.ir[3], rx}, R_AGU);
                n.pw = 1'b1; n.pwr = {r.ir[3], ry}; n.pws = PW_M2; m2s = M2_DB;
            end
            C_TRAP: exc(d.vec, 4'd0, XP_PC);
            C_TRAPCC: if (r.ir[15:12] == 4'h4 ? r.ccr[1] : cond) exc(8'd7, 4'd2, XP_PC);
            C_CHK: begin                                          // the ALU compares
                logic neg;
                neg = d.size == SZ_W ? db[15] : db[31];
                n.ccr[2:0] = 3'b000;
                if (neg || (nccr[3] == nccr[1] && !nccr[2])) begin n.ccr[3] = neg; exc(8'd6, 4'd2, XP_PC); end
            end
            C_CHK2: begin rd(AB_EA, nb(d.size), fc_ea, S_CK1); if (M68030 && ext[11]) dl = -9'sd2; end
            C_CAS: begin n.lock = 1'b1; block = 1'b1; rd(AB_EA, nb(d.size), fc_data, S_CAS1); end
            C_CAS2: begin n.lock = 1'b1; block = 1'b1; rd(AB_DX, nb(d.size), fc_data, S_C2A); end
            C_TAS: begin n.lock = 1'b1; block = 1'b1; rd(AB_EA, 3'd1, fc_data, S_TAS1); end
            C_BF: n.st = S_BF0;
            C_MOVEC: begin
                if (M68030 && r.ir[0] && !ext[11]) dl = 9'sd6;
                case (ext[11:0])
                    12'h000, 12'h001, 12'h002: begin
                        srv = ext[1] ? {2'b00, r.cacr} : {13'd0, ext[0] ? r.dfc : r.sfc};
                        if (!r.ir[0]) w_reg(ext[15:12], R_SR);
                        else if (ext[1]) begin
                            n.cacr = db[13:0] & (M68030 ? 14'h3313 : 14'h0003);
                            centry = db[2]; cclear = db[3]; dentry = db[10]; dclear = db[11];
                        end
                        else if (ext[0]) n.dfc = db[2:0];
                        else n.sfc = db[2:0];
                    end
                    12'h801, 12'h802:
                        if (!r.ir[0]) begin xs = ext[0] ? X_VBR : X_CAAR; w_reg(ext[15:12], R_AGU); end
                        else begin vbr_we = ext[0]; caar_we = ext[1]; end
                    12'h800, 12'h803, 12'h804: begin
                        w_reg(ext[15:12], R_AGU); xs = r.ir[0] ? X_DB : X_DA;
                        if (r.ir[0]) rfwa = pa;
                    end
                    default: begin n.trace = 1'b0; exc(8'd4, 4'd0, XP_IPC); end
                endcase
            end
            C_MOVES:
                if (ext[11]) begin wr(AB_EA, nb(d.size), W_DB, r.dfc, S_FIN); if (M68030) dl = -9'sd2; end
                else rd(AB_EA, nb(d.size), r.sfc, S_MVS);
            C_MMU:
                if (MMU) begin
                    if (!mmu_ok) begin n.trace = 1'b0; exc(8'd11, 4'd0, XP_IPC); end
                    else if (probe_op) rd(AB_EA, 3'd1, ptest_fc, S_MMU);
                    else if (ext[9]) wr(AB_EA, ext[15:13] == 3'b011 ? 3'd2 : 3'd4, W_AC, fc_data, mmu_wide ? S_MMW : S_FIN);
                    else rd(AB_EA, ext[15:13] == 3'b011 ? 3'd2 : 3'd4, fc_data, S_MMU);
                end else if (ext[15:13] == 3'b001 && (d.eam != E_NONE || ext[12:10] == 3'd1 || ext[12:10] == 3'd4)) ;   // PFLUSH, PLOAD: nothing to do
                else if (d.eam == E_NONE) begin n.trace = 1'b0; exc(8'd11, 4'd0, XP_IPC); end
                else if (ext[15:13] == 3'b100) ptest = 1'b1;
                else if (ext[15:11] == 5'b00001 || ext[15:10] == 6'b011000) begin                              // an ACx, or the status
                    if (ext[9]) wr(AB_EA, ext[14] ? 3'd2 : 3'd4, W_AC, fc_data, S_FIN);
                    else rd(AB_EA, ext[14] ? 3'd2 : 3'd4, fc_data, S_MMU);
                end else begin n.trace = 1'b0; exc(8'd11, 4'd0, XP_IPC); end
            C_CP: if (COPROCESSOR) n.st = S_CPE;
            C_TOSR: begin
                srv = r.ir[15:12] != 4'h0 ? op_e[15:0] : r.ir[11:9] == 3'd0 ? sr | ext[15:0] :
                      r.ir[11:9] == 3'd1 ? sr & ext[15:0] : sr ^ ext[15:0];
                if (d.priv) begin set_sr(srv); jump(J_PC); end
                else n.ccr = srv[4:0];
            end
            C_FROMSR: begin
                srv = r.ir[9] ? {11'd0, r.ccr} : sr;
                if (reg_op) w_part({1'b0, ry}, R_SR, SZ_W, 1'b1);
                else wr(AB_EA, 3'd2, W_SR, fc_data, S_FIN);
            end
            C_USP: begin
                w_reg({1'b1, ry}, R_AGU); xs = r.ir[3] ? X_DB : X_DA;
                if (!r.ir[3]) rfwa = P_USP;
            end
            C_STOP: begin set_sr(ext[15:0]); n.st = S_STOP; end
            C_RESET: begin n.cnt = 10'd511; n.st = S_RSTI; end
            C_NOP: if (writing) begin n.st = r.st; stall = 1'b1; end
            C_BKPT: begin sum(X_0, Y_0, {6'd0, ry, 2'b00}); rd(AB_AGU, 3'd2, 3'd7, S_BKPT); end
            default: begin n.trace = 1'b0; exc(d.vec, 4'd0, XP_IPC); end          // C_EXC
            endcase
        end

        // Waiting for a word costs extra if it has to come over the bus.
        if (starved && fetching) stall = 1'b1;
        // A word that never came. The step does nothing, and runs again when the word is there.
        if ((tk != 0 && qe[0]) || (tk == 2'd2 && qe[1])) begin
            tk = 2'd0; jmp = 1'b0;
            if (r.st != S_FIN) begin                              // there the last instruction ends as usual
                n = r; rfwe = 1'b0; go = 1'b0; ext_we = 1'b0;
                es = EA_KEEP; mss = M_KEEP; m2s = M2_KEEP; xis = XI_KEEP;
            end
            fault(8'd2, 16'h5000 | {13'd0, r.s, 2'b10}, FA_QPC, r.st == S_FIN ? XP_PC : XP_IPC);
            if (r.st != S_FIN) begin fds = FD_M; resume(r.st); end
        end
        left = base + dl;
        n.budget = load ? {2'b00, dec.t} : stall ? r.budget + dl : left;

        // The bus cycle. The write that ends an instruction starts when its clocks are used up.
        breq = go && !flt && !(bwe && go_ret == S_FIN && left > $signed({7'd0, d.early}));
        flush = jmp && !flt;
        if (go) begin
            n.rqn = bn; n.rqfc = bfc; n.ret = go_ret;
            if (!flt) n.st = avail && breq ? (bwe ? go_ret : S_RDW) : bwe ? S_WRI : S_RDI;
        end
        // The bus takes nothing more after a write that failed. The cycle that waits goes into the frame.
        if ((r.st == S_RDI || r.st == S_WRI) && wr_fault && !in_exc) begin
            n = r; go = 1'b0; breq = 1'b0;
            late_write(XP_IPC);
            if (!(r.ret inside {[S_RTE0:S_RTH]})) begin
                resume(r.ret); {n.c_wait, n.c_we, n.c_rq} = {1'b1, r.st == S_WRI, r.rqn[1:0], r.rqfc};
                mss = M_RQ; bfo_rq = 1'b1;
            end
            // The write that starts an instruction found no coprocessor.
            if (COPROCESSOR && r.st == S_RDI && r.ret inside {S_CPJ, S_CRC}) begin
                n = r; flt = 1'b0; fds = FD_KEEP; fas = FA_KEEP; mss = M_KEEP; bfo_rq = 1'b0;
                cp_line_f();
            end
        end
        if (flt) n.st = r.g0 && !(r.st == S_FIN && r.late) ? S_HALT : S_X0;
    end

    // The datapath. -----------------------------------------------------------------------------
    logic [31:0] agu, ax, ay, az, jbase, qpc, frame, rv;
    always_comb begin
        case (xs)
            X_DA:    ax = da;
            X_DB:    ax = db;
            X_EA:    ax = ea;
            X_M:     ax = m;
            X_M2:    ax = m2;
            X_PC:    ax = pcq;
            X_VBR:   ax = vbr;
            X_CAAR:  ax = caar;
            X_BFO:   ax = bfo;
            default: ax = '0;
        endcase
        case (ys)
            Y_W:     ay = sx16(q0);
            Y_L:     ay = {q0, q1};
            Y_B:     ay = {{24{q0[7]}}, q0[7:0]};
            Y_EXT:   ay = ext;
            Y_BFO:   ay = {{3{bfo_in[31]}}, bfo_in[31:3]};
            default: ay = '0;
        endcase
        case (zs)
            Z_XV:    az = xval;
            Z_XI:    az = xi;
            default: az = {{21{k[10]}}, k};
        endcase
        agu = ax + ay + az;
    end

    always_comb
        case (as)
            AB_DA:   baddr = da;
            AB_DB:   baddr = db;
            AB_DX:   baddr = dx;
            AB_EA:   baddr = ea;
            AB_RQ:   baddr = rqa;
            AB_FA:   baddr = fa;
            AB_CP:   baddr = {16'h0002, r.ir[11:9], 8'd0, cir};
            AB_INT:  baddr = {28'hFFF_FFFF, int_level, 1'b1};
            default: baddr = agu;
        endcase
    always_comb begin                                            // exception frames
        case (r.cnt[5:0])
            6'd0:    frame = {16'd0, r.fmt, 2'b00, r.vec, 2'b00};
            6'd1:    frame = xpc;
            6'd2:    frame = {16'd0, r.srs};
            6'd3:    frame = r.fmt == 4'h2 || mid ? ipc : {16'd0, r.ssw};
            6'd4:    frame = mid ? {13'd0, r.c_trace, r.trace_flow, r.flow, r.ir} : '0;
            6'd5:    frame = mid ? xi : fa;
            6'd6:    frame = {r.fx, r.ir};
            6'd7:    frame = fd;
            6'd8:    frame = ext;
            6'd9:    frame = m2;
            6'd10:   frame = r.ssw[8] ? pcq : fa;                 // stage B: the word that never came
            6'd11:   frame = r.c_st == S_BF2 ? bfo : xi;
            6'd13:   frame = ea;
            6'd14:   frame = {r.c_st, r.c_cnt[2:0], r.eapc, r.e2, r.e2_done, r.c_trace, r.trace_flow, r.mmv, VERSION, 2'd0, r.c_cnt[9:3], r.c_we, r.c_wait, r.c_on};
            6'd15:   frame = pcq;
            6'd16:   frame = bf[39:8];
            6'd17:   frame = {r.mask, r.flow, r.mmr, r.bfw, r.c_rq};
            6'd18:   frame = m;
            6'd19:   frame = bfo;
            default: frame = '0;
        endcase
        case (ws)
            W_M2:    bdata = m2;
            W_XI:    bdata = xi;
            W_DA:    bdata = da;
            W_DB:    bdata = db;
            W_DX:    bdata = dx;
            W_EA:    bdata = ea;
            W_PC:    bdata = pcn;
            W_AGU:   bdata = agu;
            W_SR:    bdata = {16'd0, srv};
            W_FR:    bdata = frame;
            W_AC:    bdata = mmu_q;
            W_IPC:   bdata = ipc;
            W_BF:    bdata = r.st == S_BF6 ? {24'd0, bf[7:0]} : bf[39:8] >> bf_pad;
            W_RQ:    bdata = rqd;
            default: bdata = res;
        endcase
    end
    always_comb begin                                            // register write
        case (rs)
            R_RES:   rv = res;
            R_M:     rv = m;
            R_M2:    rv = m2;
            R_LO:    rv = md_lo;
            R_HI:    rv = md_hi;
            R_HILO:  rv = {md_hi[15:0], md_lo[15:0]};
            R_SR:    rv = {16'd0, srv};
            default: rv = agu;
        endcase
        rfwd = rsx ? sxs(rv, rsz) : merge(rold ? da : db, rv, rsz);
    end
    always_comb begin                                            // jumps
        case (js)
            J_M:     jbase = m;
            J_EA:    jbase = ea;
            default: jbase = pcq;
        endcase
        flush_pc = jbase + (js == J_BR ? br_d : '0);
        qpc = qe[0] ? pcq : pcq + 32'd2;
    end

    always_ff @(posedge clk)
        if (cpu_rst) begin
            {ipc, ea, m, m2, ext, xi, rqa, rqd, vbr, caar, bfo, bf, xpc, fa, fd} <= '0;
        end else if (ce) begin
            if (ipc_we) ipc <= pcq;
            else if (ipc_m) ipc <= m;
            case (es)
                EA_AB:  ea <= baddr;
                EA_AGU: ea <= agu;
                EA_DA:  ea <= da;
                EA_M:   ea <= m;
                default: ;
            endcase
            case (mss)
                M_BUS:  m <= rdata;
                M_DA:   m <= da;
                M_M2:   m <= m2;
                M_IML:  m <= {q0, q1};
                M_IMW:  m <= {16'd0, q0};
                M_BF:   m <= bf_new;
                M_FD:   m <= fd;
                M_RQ:   m <= rqa;
                M_LAST: m <= mmu_last;
                M_IPC:  m <= ipc;
                default: ;
            endcase
            case (m2s)
                M2_M:     m2 <= m;
                M2_BUS:   m2 <= rdata;
                M2_DB:    m2 <= db;
                M2_AGU:   m2 <= agu;
                M2_RES:   m2 <= res;
                M2_BF:    m2 <= 32'((bf_get << bf_bo) >> 8);
                M2_SHIFT: m2 <= {m2[23:0], m[7:0]};
                default: ;
            endcase
            if (ext_we) ext <= d.pre == P_LONG ? {q0, q1} : sx16(q0);
            else if (ext_m) ext <= m;
            case (xis)
                XI_0:   xi <= '0;
                XI_XV:  xi <= xval;
                XI_AGU: xi <= agu;
                XI_M:   xi <= m;
                default: ;
            endcase
            if (go) begin rqa <= baddr; if (bwe) rqd <= bdata; end
            if (vbr_we) vbr <= is_cp ? m : db;
            if (caar_we) caar <= is_cp ? m : db;
            if (bf0) bfo <= bfo_in;
            else if (bfo_m) bfo <= m;
            else if (bfo_rq) bfo <= rqd;
            if (bf2) bf <= bf_get;
            else if (bf4) bf <= bf_put;
            case (xps)
                XP_IPC: xpc <= ipc;
                XP_PC:  xpc <= pcq;
                XP_JMP: xpc <= flush_pc;
                default: ;
            endcase
            case (fas)
                FA_JMP: fa <= flush_pc;
                FA_BUS: fa <= now_addr;
                FA_WR:  fa <= f_addr;
                FA_QPC: fa <= qpc;
                FA_AGU: fa <= agu;
                default: ;
            endcase
            case (fds)
                FD_WR:   fd <= f_data;
                FD_PART: fd <= now_part;
                FD_M:    fd <= m;
                default: ;
            endcase
        end

    always_ff @(posedge clk)
        if (cpu_rst) begin
            r.st <= S_RES0; r.ret <= S_FIN; r.d <= IDLE; r.s <= 1'b1; r.im <= 3'd7; r.g0 <= 1'b1;
            r.ir <= '0; r.fx <= '0; r.budget <= '0; r.ccr <= '0; r.cacr <= '0;
            r.sfc <= '0; r.dfc <= '0; r.mask <= '0; r.cnt <= '0; r.mmr <= '0; r.bfw <= '0;
            r.pwr <= '0; r.pws <= PW_M2; r.vec <= '0; r.fmt <= '0; r.srs <= '0; r.ssw <= '0;
            r.lvl <= '0; r.c_on <= '0; r.c_st <= S_FIN; r.c_cnt <= '0; r.c_trace <= '0; r.c_wait <= '0; r.c_we <= '0; r.c_rq <= '0; r.late <= '0; r.part <= '0; r.eapc <= '0; r.e2 <= '0;
            r.e2_done <= '0; r.lock <= '0; r.t1 <= '0; r.t0 <= '0; r.ms <= '0; r.mmv <= '0; r.pw <= '0;
            r.intr <= '0; r.trace <= '0; r.trace_flow <= '0; r.flow <= '0; r.rqn <= '0; r.rqfc <= '0;
        end else if (ce) r <= n;

    // The registers of the MMU, or the access control registers. The bits without a function read as zero.
    logic [15:0] mmusr;
    logic [31:0] mmu_q;
    always_comb
        if (!ext[14]) mmu_q = ac[ext[10]];
        else if (ext[13] || !MMU) mmu_q = {16'd0, mmusr};
        else if (!ext[11]) mmu_q = tc;
        else mmu_q = r.st == S_MMW ? (ext[10] ? crp[31:0] : srp[31:0]) : ext[10] ? crp[63:32] : srp[63:32];
    assign mmu_flush = MMU && ac_we && !ext[8] && ext[14:13] != 2'b11;
    generate if (MMU) begin : g_mmu
        always_ff @(posedge clk)
            if (cpu_rst) begin tc <= '0; crp <= '0; srp <= '0; mmusr <= '0; end
            else if (ce) begin
                if (ac_we && ext[14:13] == 2'b11) mmusr <= m[15:0] & 16'hEE47;
                if (r.st == S_MMU && probe_op && ext[15]) mmusr <= mmu_status;
                if (ac_we && ext[14:13] == 2'b10)
                    case (ext[11:10])
                        2'b10:   srp <= {m2 & 32'hFFFF0003, m};
                        2'b11:   crp <= {m2 & 32'hFFFF0003, m};
                        default: tc <= {m[31] && !mmu_bad, 5'd0, m[25:0]};
                    endcase
            end
    end else begin : g_no_mmu
        assign {tc, crp, srp} = '0;
        assign mmusr = {9'd0, ac_hit, 6'd0};
    end endgenerate

    assign ptest_fc = ext[4] ? ext[2:0] : ext[3] ? db[2:0] : ext[0] ? r.dfc : r.sfc;
    always_ff @(posedge clk)
        if (cpu_rst || !M68030) begin ac[0] <= '0; ac[1] <= '0; ac_hit <= 1'b0; end
        else if (ce) begin
            if (ac_we && ext[14]) ac_hit <= m[6];
            if (ac_we && !ext[14]) ac[ext[10]] <= m & 32'hFFFF8777;
            if (ptest) ac_hit <= ac_match(ac[0], ea[31:24], ptest_fc, ext[9], 1'b0) || ac_match(ac[1], ea[31:24], ptest_fc, ext[9], 1'b0);
        end

    assign reset_out = r.st == S_RSTI;
    assign halt_out  = r.st == S_HALT;
endmodule
// verilator lint_on MULTIDRIVEN

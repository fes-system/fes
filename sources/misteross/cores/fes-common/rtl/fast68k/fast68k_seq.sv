// SPDX-License-Identifier: GPL-3.0-or-later
// The sequencer: rarer instructions, addresses that the decoder does not do, exceptions, and the supervisor's registers.
//
// It takes the instruction's words one by one from the queue and issues micro-operations into the same pipeline. Where it
// has to look at a result, or changes a register of its own, it waits until the pipeline is empty (drained) and reads
// the micro-operations' registers T0 to T2 directly. An instruction whose address alone is too complex goes back into the
// window with (EAT) in place of that address.
//
// The rule that makes every instruction restartable: all accesses that may be refused come before the first change
// that cannot be done twice. An address register that a finished micro-operation has moved is put back by the core.
module fast68k_seq import fast68k_pkg::*; (
    input  logic        clk, rst,
    input  logic        start, input logic [15:0] start_op, input logic [31:1] pc,
    input  logic        flush, idle,                                 // idle: ID stands between two instructions and the pipeline is empty
    input  logic        issued, input logic retired, retired_jump, input logic [31:1] rpc,
    output logic        busy, block,                                 // block: ID must not begin an instruction
    // Words
    input  logic        word_v, word_bad, input logic [15:0] word, input logic starved, input logic [31:1] starved_at, output logic pop,
    // Micro-operations
    output logic        uv, ulast, output uop_t u, input logic uack, output logic [31:1] npc,
    output logic        put, output logic [15:0] put_op, output logic [15:0] put_x [3], output logic [3:0] put_len, output logic put_step, put_eat,
    // The pipeline's registers
    input  logic        drained, input logic [31:0] t0, t1, t2, a7, input logic [4:0] ccr,
    output logic        a7_we, output logic [31:0] a7_d, output logic ccr_we, output logic [4:0] ccr_d,
    // Exceptions found on the way
    input  exc_t        wx, input logic [31:0] wx_at, input logic [15:0] wx_ssw, input logic wx_done, input logic [31:0] wx_data, input logic [31:1] wx_npc,
    input  logic [2:0]  ipl,
    output logic        sup, output logic halted, reset_out,
    // Memory unit
    output mmu_t        mmu, output logic ic_on,
    output logic        cmd, output cmd_t cmd_op, output logic [1:0] cmd_scope, output logic [31:0] cmd_at, output logic cmd_s, input logic cmd_done, input logic [31:0] cmd_sr,
    output logic        ic_clear, input logic ic_clearing,
    // FPU
    input  logic        fp_idle, fp_serial, fp_pend, input logic [7:0] fp_vec, input logic [1:0] fp_frame, output logic fp_taken
);
    typedef enum logic [4:0] {S_IDLE, S_OP, S_PRE, S_EA, S_EAL, S_BD, S_BDL, S_OD, S_ODL, S_EAP, S_EAU, S_EAU2, S_RUN, S_PUT, S_MLOAD, S_MDST, S_MWORD, S_FETCH} state_t;
    state_t s, er;
    kind_t k; logic [15:0] op; logic [4:0] ph; logic [15:0] sx [3]; logic [1:0] npre, pi; logic [3:0] nw;
    // Supervisor registers
    logic [1:0] tr; logic m; logic [2:0] im, sfc, dfc; logic [31:0] usp, msp, isp, vbr, mmusr; logic [31:0] urp, srp; logic [15:0] tc; logic [31:0] cacr;
    wire [15:0] sr = {tr, sup, m, 1'b0, im, 3'd0, ccr};
    logic [31:0] itt0, itt1, dtt0, dtt1;
    assign mmu.itt0 = itt0; assign mmu.itt1 = itt1; assign mmu.dtt0 = dtt0; assign mmu.dtt1 = dtt1;
    assign mmu.e = tc[15]; assign mmu.p = tc[14]; assign mmu.urp = urp[31:9]; assign mmu.srp = srp[31:9]; assign mmu.dc = cacr[31]; assign ic_on = cacr[15];
    // Pending events
    logic exc_p, tr_due, tr_after, in_exc, nmi; logic [2:0] ipl_q; logic [1:0] tmode; logic [31:1] ipc;
    logic [7:0] vec; logic [3:0] fmt; logic [31:1] epc; logic [31:0] eat, ewd, eea; logic [15:0] essw, osr; logic [7:0] ewb; logic irq_x; logic [2:0] lvl;
    wire irq = (ipl_q > im && ipl_q != 3'd7) || nmi;
    assign block = exc_p || tr_due || irq || (tr != 0 && !idle) || s != S_IDLE;
    assign busy = s != S_IDLE;
    assign npc = pc + 31'(nw);
    assign put_len = nw;
    // Address calculation
    logic [5:0] em; logic [1:0] esz; logic [15:0] xw; logic [31:0] bd, od; logic [31:1] wpc, xpc;
    wire idx = em[5:3] == 3'd6 || em == 6'o73;
    wire ind = idx && xw[8] && xw[2:0] != 0;
    // Bit fields, MOVEM
    logic [31:0] bo; logic [5:0] bw; logic [15:0] mask; logic [3:0] mreg; logic [31:0] mad; logic mlast, copied;
    wire [2:0] bn = 3'((7'(bo[2:0]) + 7'(bw) + 7'd7) >> 3);
    wire [2:0] bop = op[10:8]; wire bmem = op[5:3] != 0; wire bmod = bop == 3'd2 || bop == 3'd4 || bop == 3'd6 || bop == 3'd7; wire btwo = bn == 3'd3 || bn == 3'd5;
    wire [1:0] bsz = bn == 3'd1 ? 2'd0 : bn <= 3'd3 ? 2'd1 : 2'd2;
    always_comb begin mreg = 4'd0; for (int i = 15; i >= 0; i--) if (mask[i]) mreg = 4'(i); end
    assign mlast = (mask & (mask - 16'd1)) == 0;
    wire [15:0] w_mask = sx[0];
    logic [4:0] bits; always_comb begin bits = '0; for (int i = 0; i < 16; i++) bits += 5'(w_mask[i]); end
    logic [6:0] total; always_ff @(posedge clk) total <= op[6] ? {bits, 2'b00} : {1'b0, bits, 1'b0};
    // MOVEC
    logic [31:0] cr; logic cr_ok;
    always_comb begin
        cr = '0; cr_ok = 1'b1;
        case (sx[0][11:0])
            12'h000: cr = 32'(sfc); 12'h001: cr = 32'(dfc); 12'h002: cr = cacr; 12'h003: cr = 32'(tc); 12'h004: cr = itt0; 12'h005: cr = itt1; 12'h006: cr = dtt0; 12'h007: cr = dtt1;
            12'h800: cr = usp; 12'h801: cr = vbr; 12'h803: cr = m ? a7 : msp; 12'h804: cr = m ? isp : a7; 12'h805: cr = mmusr; 12'h806: cr = urp; 12'h807: cr = srp;
            default: cr_ok = 1'b0;
        endcase
    end
    // The access error's frame above the first eight bytes, from the top.
    logic [31:0] fw;
    always_comb case (ph)
        5'd7: fw = ewd;                                               // WB2D
        5'd8: fw = eat;                                               // WB2A
        5'd11: fw = eat;                                              // fault address
        5'd12: fw = {8'd0, ewb, 16'd0};                               // WB2S, WB1S
        5'd13: fw = {essw, 16'd0};                                    // SSW, WB3S
        5'd14: fw = eea;
        default: fw = '0;
    endcase
    // FPU instructions. An operand is fmask's items of fper long words each; fper is 0 if there is none.
    logic [7:0] fmask; logic [1:0] fper, fwd; logic [6:0] ftot; logic [4:0] fidx;
    wire [15:0] fc = sx[0]; wire [2:0] ff = fc[12:10];
    wire fgen = op[8:6] == 3'd0, fcond = op[8:6] == 3'd1;
    wire fnear = op[5:3] inside {3'd2, 3'd3, 3'd4}, freg = op[5:4] == 2'd0, fimm = op[5:0] == 6'o74;
    wire fout = fc[15:13] == 3'd3, fctl = fc[15:14] == 2'd2, fmm = fc[15:14] == 2'd3;
    wire fin_mem = fc[15:13] == 3'd2 && ff != 3'd7;                  // a source operand; 7 is FMOVECR
    wire fpacked = (fin_mem && ff == 3'd3 && hw(fc[6:0])) || (fout && ff[1:0] == 2'd3);
    wire fsoft = fpacked || (fc[15:13] == 3'd2 && ff == 3'd7) || (!fc[15] && !fc[13] && !hw(fc[6:0]));
    wire [1:0] fsz = fctl || fmm ? 2'd2 : ff == 3'd4 ? 2'd1 : ff == 3'd6 ? 2'd0 : 2'd2;
    wire [2:0] flong = fmm || ff inside {3'd2, 3'd3, 3'd7} ? 3'd3 : !fctl && ff == 3'd5 ? 3'd2 : 3'd1;
    logic fbad;
    always_comb begin
        fbad = 1'b0;
        case (fc[15:13])
            3'd0: fbad = !hw(fc[6:0]) && !by_software(fc[6:0]);
            3'd1: fbad = 1'b1;
            3'd2: fbad = ff != 3'd7 && ((!hw(fc[6:0]) && !by_software(fc[6:0])) || op[5:3] == 3'd1 || (freg && flong != 3'd1));
            3'd3: fbad = op[5:3] == 3'd1 || (freg && flong != 3'd1) || (op[5:3] == 3'd7 && op[2:0] > 3'd1);
            3'd4: fbad = freg && (ff & (ff - 3'd1)) != 0 || (op[5:3] == 3'd1 && ff != 3'd1);
            3'd5: fbad = freg && (ff & (ff - 3'd1)) != 0 || (op[5:3] == 3'd1 && ff != 3'd1) || (op[5:3] == 3'd7 && op[2:0] > 3'd1);
            3'd6: fbad = freg || op[5:3] == 3'd4 || fimm;
            default: fbad = freg || op[5:3] == 3'd3 || (op[5:3] == 3'd7 && op[2:0] > 3'd1);
        endcase
    end
    logic [2:0] fitem; always_comb begin fitem = 3'd0; for (int i = 7; i >= 0; i--) if (fmask[i]) fitem = 3'(i); end
    wire flast = fwd + 2'd1 >= fper; wire fend = flast && (fmask & (fmask - 8'd1)) == 0;
    logic [3:0] fbits; always_comb begin fbits = '0; for (int i = 0; i < 8; i++) fbits += 4'(fmask[i]); end
    wire [7:0] flist = fc[11] ? t0[7:0] : fc[7:0];
    // Uops -----------------------------------------------------------------------------------
    logic go;                                                          // the phase is over
    logic [4:0] nph; logic fin;                                        // the next one; the instruction is over (its last micro-operation goes)
    task automatic ea_at(input logic [31:0] d); u.bv = 1'b1; u.bt = 1'b1; u.disp = d; endtask
    task automatic move(input src_t a, input logic [4:0] ra, rd); u.op = A_MOVE; u.sz = 2'd2; u.a = a; u.ra = ra; u.wr = 1'b1; u.rd = rd; u.wl = 1'b1; endtask
    task automatic load(input logic [1:0] sz, input logic [4:0] rd); u.op = A_MOVE; u.sz = sz; u.a = S_MEM; u.ld = 1'b1; u.wr = 1'b1; u.rd = rd; u.wl = 1'b1; endtask
    task automatic store(input logic [1:0] sz, input logic [4:0] ra); u.op = A_MOVE; u.sz = sz; u.a = S_REG; u.ra = ra; u.st = 1'b1; endtask
    task automatic an(input logic [2:0] r, input logic [31:0] d); u.bv = 1'b1; u.base = r; u.disp = d; endtask
    task automatic push(input logic [1:0] sz, input logic [31:0] d);
        u.op = A_MOVE; u.sz = sz; u.a = S_IMM; u.imm = d; u.st = 1'b1; u.bv = 1'b1; u.base = 3'd7; u.ua = 3'd7; u.upd = 1'b1; u.disp = sz == 2'd2 ? -32'd4 : -32'd2;
    endtask
    task automatic jump(input src_t a, input logic [4:0] ra, input logic [31:0] d); u.op = A_MOVE; u.sz = 2'd2; u.a = a; u.ra = ra; u.imm = d; u.br = B_IND; u.dumb = 1'b1; endtask
    wire predec = op[5:3] == 3'd4, post = op[5:3] == 3'd3;
    wire near = op[5:3] inside {3'd2, 3'd3, 3'd4, 3'd5};             // MOVEM: addresses that need no EAT
    task automatic m_at(input logic [31:0] d); u.bv = 1'b1; u.bt = !near || copied; u.base = op[2:0]; u.disp = d; endtask
    task automatic f_at(input logic [31:0] d); u.bv = 1'b1; u.bt = !fnear; u.base = op[2:0]; u.disp = d; endtask
    logic m16_src, m16_dst; logic [2:0] m16_ay;                          // MOVE16: which side is a register
    assign m16_src = op[5] || !op[3]; assign m16_dst = op[5] || op[3]; assign m16_ay = op[5] ? sx[0][14:12] : op[2:0];
    wire [31:0] abs16 = {sx[0], sx[1][15:4], 4'd0};
    logic [2:0] mp_i; assign mp_i = ph[3:1];
    wire [2:0] mp_n = op[6] ? 3'd4 : 3'd2;
    wire [5:0] mp_sh = {3'(mp_n - 3'd1 - mp_i), 3'd0};
    // Not written in the ternary below: Verilator 5.020 sign-extends a joined pair there, over the fields above imm.
    logic [31:0] fimm_v; assign fimm_v[31:16] = fsz == 2'd2 ? sx[1] : 16'd0; assign fimm_v[15:0] = fsz == 2'd2 ? sx[2] : sx[1];
    wire [31:0] sxd = 32'(signed'(sx[0]));
    always_comb begin
        u = '0; uv = 1'b0; nph = ph + 5'd1; fin = 1'b0; go = 1'b0; pop = 1'b0;
        case (s)
            S_PRE, S_EA, S_EAL, S_BD, S_BDL, S_OD, S_ODL, S_MWORD:
                pop = word_v && !word_bad && !(s == S_EA && em[5:3] inside {3'd2, 3'd3, 3'd4});
            S_FETCH: begin uv = 1'b1; u.tr = starved ? T_FETCH : T_AGAIN; end      // give up; W throws the instruction away
            S_EAU: begin
                uv = 1'b1; u.sz = esz; u.disp = bd; u.base = em[2:0]; u.ua = em[2:0]; u.inc = esz == 2'd0 ? (em[2:0] == 3'd7 ? 3'd2 : 3'd1) : esz == 2'd1 ? 3'd2 : 3'd4;
                case (em[5:3])
                    3'd2, 3'd5: u.bv = 1'b1;
                    3'd3: begin u.bv = 1'b1; u.upd = 1'b1; u.post = 1'b1; end
                    3'd4: begin u.bv = 1'b1; u.upd = 1'b1; u.disp = -32'(u.inc); end
                    3'd6: u.bv = !(xw[8] && xw[7]);
                    default: ;
                endcase
                u.idx = xw[15:12]; u.xw = !xw[11]; u.scale = xw[10:9]; u.xv = idx && !(xw[8] && (xw[6] || xw[2]));
                if (ind) load(2'd2, EAT);
                else begin move(S_AG, 5'd0, EAT); end
            end
            S_EAU2: begin
                uv = 1'b1; ea_at(od); u.idx = xw[15:12]; u.xw = !xw[11]; u.scale = xw[10:9]; u.xv = !xw[6] && xw[2]; move(S_AG, 5'd0, EAT);
            end
            S_MLOAD: begin uv = 1'b1; ea_at('0); load(esz, TMP); end
            S_RUN: case (k)
                K_MOVEP: begin
                    uv = 1'b1; an(op[2:0], sxd + {28'd0, mp_i, 1'b0});
                    if (op[7]) begin
                        if (!ph[0]) begin u.op = A_LSR; u.sz = 2'd2; u.a = S_IMM; u.imm = 32'(mp_sh); u.b = S_REG; u.rb = {2'b00, op[11:9]}; u.wr = 1'b1; u.rd = TMP; u.wl = 1'b1; end
                        else begin store(2'd0, TMP); fin = mp_i == mp_n - 3'd1; end
                    end else begin
                        if (!ph[0]) begin load(2'd0, T1); u.wl = 1'b0; u.b = S_REG; u.rb = T1; end
                        else if (mp_i != mp_n - 3'd1) begin u.op = A_LSL; u.sz = 2'd2; u.a = S_IMM; u.imm = 32'd8; u.b = S_REG; u.rb = T1; u.wr = 1'b1; u.rd = T1; u.wl = 1'b1; end
                        else begin u.op = A_MOVE; u.sz = op[6] ? 2'd2 : 2'd1; u.a = S_REG; u.ra = T1; u.b = S_REG; u.rb = {2'b00, op[11:9]}; u.wr = 1'b1; u.rd = u.rb; fin = 1'b1; end
                    end
                end
                K_CHK2: begin
                    uv = 1'b1;
                    case (ph)
                        5'd0: begin ea_at('0); load(esz, T1); end
                        5'd1: begin ea_at(32'd1 << esz); load(esz, T2); end
                        5'd2: begin u.op = A_LATCH; u.sz = 2'd2; u.a = S_REG; u.ra = {1'b0, sx[0][15:12]}; end
                        default: begin u.op = A_CMP2; u.sz = esz; u.a = S_REG; u.ra = T1; u.b = S_REG; u.rb = T2; u.imm = {30'd0, sx[0][11], sx[0][15]}; u.fl = 1'b1; u.tr = T_UNIT; fin = 1'b1; end
                    endcase
                end
                K_CAS: case (ph)
                    5'd0: begin uv = 1'b1; ea_at('0); u.sz = esz; u.st = 1'b1; u.probe = 1'b1; end
                    5'd1: begin uv = 1'b1; ea_at('0); load(esz, TMP); end
                    5'd2: begin uv = 1'b1; u.op = A_CMP; u.sz = esz; u.a = S_REG; u.ra = {2'b00, sx[0][2:0]}; u.b = S_REG; u.rb = TMP; u.fl = 1'b1; end
                    5'd3: begin go = drained; nph = ccr[2] ? 5'd4 : 5'd5; end
                    5'd4: begin uv = 1'b1; ea_at('0); store(esz, {2'b00, sx[0][8:6]}); fin = 1'b1; end
                    default: begin uv = 1'b1; u.op = A_MOVE; u.sz = esz; u.a = S_REG; u.ra = TMP; u.b = S_REG; u.rb = {2'b00, sx[0][2:0]}; u.wr = 1'b1; u.rd = u.rb; fin = 1'b1; end
                endcase
                K_CAS2: begin
                    u.xv = 1'b1; u.idx = ph inside {5'd0, 5'd7} ? sx[0][15:12] : sx[1][15:12]; uv = ph != 5'd3 && ph != 5'd5;
                    case (ph)
                        5'd0: load(esz, TMP);
                        5'd1: load(esz, T1);
                        5'd2: begin u.op = A_CMP; u.sz = esz; u.a = S_REG; u.ra = {2'b00, sx[0][2:0]}; u.b = S_REG; u.rb = TMP; u.fl = 1'b1; end
                        5'd3: begin go = drained; nph = ccr[2] ? 5'd4 : 5'd9; end
                        5'd4: begin u.op = A_CMP; u.sz = esz; u.a = S_REG; u.ra = {2'b00, sx[1][2:0]}; u.b = S_REG; u.rb = T1; u.fl = 1'b1; end
                        5'd5: begin go = drained; nph = ccr[2] ? 5'd6 : 5'd9; end
                        5'd6: begin u.sz = esz; u.st = 1'b1; u.probe = 1'b1; end
                        5'd7: store(esz, {2'b00, sx[0][8:6]});
                        5'd8: begin store(esz, {2'b00, sx[1][8:6]}); fin = 1'b1; end
                        5'd9: begin u.op = A_MOVE; u.sz = esz; u.a = S_REG; u.ra = T1; u.b = S_REG; u.rb = {2'b00, sx[1][2:0]}; u.wr = 1'b1; u.rd = u.rb; end
                        default: begin u.op = A_MOVE; u.sz = esz; u.a = S_REG; u.ra = TMP; u.b = S_REG; u.rb = {2'b00, sx[0][2:0]}; u.wr = 1'b1; u.rd = u.rb; fin = 1'b1; end
                    endcase
                end
                K_MOVES: begin
                    uv = 1'b1; fin = 1'b1; ea_at('0); u.ovr = 1'b1; u.ovs = sx[0][11] ? dfc[2] : sfc[2];
                    if (sx[0][11]) store(esz, {1'b0, sx[0][15:12]});
                    else begin load(esz, {1'b0, sx[0][15:12]}); u.wl = sx[0][15]; u.asx = sx[0][15]; u.op = sx[0][15] && esz == 2'd0 ? A_EXTBL : A_MOVE; u.b = S_REG; u.rb = u.rd; end
                end
                K_IMMSR: if (ph == 0) go = drained; else begin uv = 1'b1; fin = 1'b1; if (op[6]) jump(S_IMM, 5'd0, {npc, 1'b0}); end
                K_FROMSR: begin
                    uv = drained; fin = 1'b1; u.op = A_MOVE; u.sz = 2'd1; u.a = S_IMM; u.imm = op[9] ? {27'd0, ccr} : {16'd0, sr};
                    if (op[5:3] == 0) begin u.b = S_REG; u.rb = {2'b00, op[2:0]}; u.wr = 1'b1; u.rd = u.rb; end else begin u.st = 1'b1; ea_at('0); end
                end
                K_TOSR: case (ph)
                    5'd0: begin
                        uv = 1'b1;
                        if (op[5:3] == 0) move(S_REG, {2'b00, op[2:0]}, TMP);
                        else if (op[5:0] == 6'o74) begin move(S_IMM, 5'd0, TMP); u.imm = 32'(sx[0]); end
                        else begin ea_at('0); load(2'd1, TMP); end
                    end
                    5'd1: go = drained;
                    default: begin uv = 1'b1; fin = 1'b1; if (op[9]) jump(S_IMM, 5'd0, {npc, 1'b0}); end
                endcase
                K_LINKL: begin
                    uv = 1'b1; an(3'd7, 32'd0); u.sz = 2'd2;
                    case (ph)
                        5'd0: begin u.op = A_MOVE; u.st = 1'b1; u.a = op[2:0] == 3'd7 ? S_AG : S_REG; u.ra = {2'b01, op[2:0]}; u.upd = 1'b1; u.ua = 3'd7; u.disp = -32'd4; end
                        5'd1: begin u.upd = 1'b1; u.ua = op[2:0]; end
                        default: begin u.upd = 1'b1; u.ua = 3'd7; u.disp = {sx[0], sx[1]}; fin = 1'b1; end
                    endcase
                end
                K_MOVEM: case (ph)                                   // from An itself if the address is simple, else from EAT
                    5'd1: begin uv = 1'b1; m_at(mad + 32'(total) - 32'd1); u.probe = 1'b1; nph = 5'd3; end       // is all that is read allowed?
                    5'd4: begin uv = 1'b1; fin = 1'b1; an(op[2:0], predec ? -32'(total) : 32'(total)); u.upd = post || predec; u.ua = op[2:0]; end
                    default:
                        if (w_mask == 0) begin uv = 1'b1; fin = 1'b1; end
                        else if (ph == 0 && op[10] && near && !post && !copied && w_mask[{1'b1, op[2:0]}]) begin      // An is overwritten on the way
                            uv = 1'b1; an(op[2:0], 32'd0); move(S_AG, 5'd0, EAT); nph = 5'd0;
                        end else if (ph == 0 && op[10] && mmu.e) begin go = 1'b1; nph = 5'd1; end
                        else if (ph == 0 && predec && w_mask[4'd7 - 4'(op[2:0])]) begin                          // -(An) stores An one step down
                            uv = 1'b1; an(op[2:0], op[6] ? -32'd4 : -32'd2); move(S_AG, 5'd0, T5); nph = 5'd3;
                        end else begin
                            uv = 1'b1; m_at(mad); nph = !mlast ? 5'd3 : 5'd4;
                            if (op[10]) begin load(op[6] ? 2'd2 : 2'd1, post && mreg == {1'b1, op[2:0]} ? TMP : {1'b0, mreg}); u.asx = 1'b1; end
                            else store(op[6] ? 2'd2 : 2'd1, predec ? (~mreg == {1'b1, op[2:0]} ? T5 : {1'b0, ~mreg}) : {1'b0, mreg});
                            fin = mlast && !(post || predec);
                        end
                endcase
                K_USP: case (ph)
                    5'd0: begin
                        uv = 1'b1;
                        if (op[3]) begin move(S_IMM, 5'd0, {2'b01, op[2:0]}); u.imm = usp; fin = 1'b1; end else move(S_REG, {2'b01, op[2:0]}, TMP);
                    end
                    5'd1: go = drained;
                    default: begin uv = 1'b1; fin = 1'b1; end
                endcase
                K_RESET: if (ph != 5'd31) go = drained; else begin uv = 1'b1; fin = 1'b1; end
                K_STOP: case (ph)
                    5'd0: go = drained;
                    5'd1: go = irq || tmode[1];
                    default: begin uv = 1'b1; fin = 1'b1; jump(S_IMM, 5'd0, {npc, 1'b0}); end
                endcase
                K_RTE: case (ph)
                    5'd0: begin uv = 1'b1; an(3'd7, 32'd0); load(2'd1, TMP); end
                    5'd1: begin uv = 1'b1; an(3'd7, 32'd2); load(2'd2, T1); end
                    5'd2: begin uv = 1'b1; an(3'd7, 32'd6); load(2'd1, T2); end
                    5'd3: go = drained;
                    5'd4: begin go = 1'b1; nph = t2[15:12] == 4'd1 ? 5'd6 : 5'd5; end
                    5'd5: begin uv = 1'b1; fin = 1'b1; jump(S_REG, T1, 32'd0); end
                    default: begin go = 1'b1; nph = 5'd0; end
                endcase
                K_TRAPCC: begin uv = 1'b1; fin = 1'b1; u.tr = T_COND; u.cc = op[15:12] == 4'h4 ? 4'd9 : op[11:8]; end
                K_RTR: case (ph)
                    5'd0: begin uv = 1'b1; an(3'd7, 32'd0); load(2'd1, TMP); end
                    5'd1: begin uv = 1'b1; an(3'd7, 32'd2); load(2'd2, T1); end
                    5'd2: go = drained;
                    default: begin uv = 1'b1; fin = 1'b1; jump(S_REG, T1, 32'd0); an(3'd7, 32'd6); u.upd = 1'b1; u.ua = 3'd7; end
                endcase
                K_MOVEC: case (ph)
                    5'd0: if (op[0]) begin uv = cr_ok; move(S_REG, {1'b0, sx[0][15:12]}, TMP); end
                          else begin uv = drained && cr_ok; fin = 1'b1; move(S_IMM, 5'd0, {1'b0, sx[0][15:12]}); u.imm = cr; end
                    5'd1: go = drained;
                    5'd2: go = !cmd && !ic_clear && !ic_clearing;
                    default: begin uv = 1'b1; fin = 1'b1; jump(S_IMM, 5'd0, {npc, 1'b0}); end
                endcase
                K_PACK: begin
                    uv = 1'b1; u.imm = sxd;
                    if (!op[3]) begin u.op = op[6] ? A_PACK : A_UNPK; u.sz = op[6] ? 2'd0 : 2'd1; u.a = S_REG; u.ra = {2'b00, op[2:0]}; u.b = S_REG; u.rb = {2'b00, op[11:9]}; u.wr = 1'b1; u.rd = u.rb; fin = 1'b1; end
                    else case (ph)
                        5'd0: begin an(op[2:0], op[6] || op[2:0] == 3'd7 ? -32'd2 : -32'd1); load(op[6] ? 2'd1 : 2'd0, TMP); u.upd = 1'b1; u.ua = op[2:0]; end
                        5'd1: begin u.op = op[6] ? A_PACK : A_UNPK; u.sz = 2'd2; u.a = S_REG; u.ra = TMP; u.wr = 1'b1; u.rd = TMP; u.wl = 1'b1; end
                        default: begin an(op[11:9], !op[6] || op[11:9] == 3'd7 ? -32'd2 : -32'd1); store(op[6] ? 2'd0 : 2'd1, TMP); u.upd = 1'b1; u.ua = op[11:9]; fin = 1'b1; end
                    endcase
                end
                K_BF: case (ph)
                    5'd0: begin uv = 1'b1; move(S_REG, {2'b00, sx[0][8:6]}, TMP); if (!sx[0][11]) begin uv = 1'b0; go = 1'b1; end nph = sx[0][11] || sx[0][5] ? 5'd1 : 5'd3; end
                    5'd1: begin uv = 1'b1; move(S_REG, {2'b00, sx[0][2:0]}, T1); if (!sx[0][5]) begin uv = 1'b0; go = 1'b1; end end
                    5'd2: go = drained;
                    5'd3: begin go = !bmem; uv = bmem; ea_at({{3{bo[31]}}, bo[31:3]}); move(S_AG, 5'd0, EAT); nph = bop == 3'd7 ? 5'd4 : bmem ? 5'd5 : 5'd8; end
                    5'd4: begin uv = 1'b1; u.op = A_LATCH; u.sz = 2'd2; u.a = S_REG; u.ra = {2'b00, sx[0][14:12]}; nph = bmem ? 5'd5 : 5'd8; end
                    5'd5: begin uv = 1'b1; ea_at('0); load(bsz, T3); nph = btwo ? 5'd6 : 5'd8; end
                    5'd6: begin uv = 1'b1; ea_at(32'(bn) - 32'd1); load(2'd0, T4); nph = bmod ? 5'd7 : 5'd8; end
                    5'd7: begin uv = 1'b1; ea_at(32'(bn) - 32'd1); u.st = 1'b1; u.probe = 1'b1; end
                    5'd8: begin
                        uv = 1'b1; u.op = A_BF; u.sz = 2'd2; u.a = S_REG; u.ra = bmem ? T3 : {2'b00, op[2:0]}; u.b = S_REG; u.rb = T4; u.fl = 1'b1; u.wl = 1'b1;
                        u.imm = {15'd0, bop, bmem ? bn : 3'd0, bmem ? {2'b00, bo[2:0]} : bo[4:0], bw};
                        u.wr = bop != 3'd0; u.rd = bmod ? (bmem ? T3 : {2'b00, op[2:0]}) : bop == 3'd5 ? T5 : {2'b00, sx[0][14:12]};
                        fin = bop != 3'd5 && !(bmod && bmem); nph = bop == 3'd5 ? 5'd9 : btwo ? 5'd10 : 5'd11;
                    end
                    5'd9: begin uv = 1'b1; fin = 1'b1; u.op = A_ADD; u.sz = 2'd2; u.a = S_IMM; u.imm = bo; u.b = S_REG; u.rb = T5; u.wr = 1'b1; u.rd = {2'b00, sx[0][14:12]}; u.wl = 1'b1; end
                    5'd10: begin uv = 1'b1; u.op = A_BFLO; u.sz = 2'd2; u.imm = 32'(bn == 3'd3); u.wr = 1'b1; u.rd = T4; u.wl = 1'b1; u.a = S_REG; end
                    5'd11: begin uv = 1'b1; ea_at('0); store(bsz, T3); fin = !btwo; end
                    default: begin uv = 1'b1; ea_at(32'(bn) - 32'd1); store(2'd0, T4); fin = 1'b1; end
                endcase
                K_MMU, K_CACHE: case (ph)
                    5'd0: begin uv = 1'b1; move(S_REG, {2'b01, op[2:0]}, TMP); end
                    5'd1: go = drained;
                    5'd2: go = !cmd && !ic_clear && !ic_clearing;
                    default: begin uv = 1'b1; fin = 1'b1; jump(S_IMM, 5'd0, {npc, 1'b0}); end
                endcase
                K_MOVE16: case (ph)
                    5'd0: begin
                        uv = m16_src; go = !m16_src; move(S_IMM, 5'd0, EAT); u.op = A_AND; u.imm = 32'hFFFFFFF0; u.b = S_REG; u.rb = {2'b01, op[2:0]};
                    end
                    5'd1, 5'd2, 5'd3, 5'd4: begin
                        uv = 1'b1; if (m16_src) ea_at('0); else u.disp = abs16;
                        u.disp[3:2] = 2'(ph - 5'd1); load(2'd2, TMP + ph - 5'd1);
                    end
                    5'd5: begin
                        uv = m16_dst; go = !m16_dst; move(S_IMM, 5'd0, EAT); u.op = A_AND; u.imm = 32'hFFFFFFF0; u.b = S_REG; u.rb = {2'b01, m16_ay};
                    end
                    5'd6, 5'd7, 5'd8, 5'd9: begin
                        uv = 1'b1; if (m16_dst) ea_at('0); else u.disp = abs16;
                        u.disp[3:2] = 2'(ph - 5'd6); store(2'd2, TMP + ph - 5'd6);
                    end
                    5'd10: begin
                        uv = 1'b1; an(op[2:0], 32'd16); u.ua = op[2:0]; u.upd = op[5] || !op[4]; fin = !(op[5] && m16_ay != op[2:0]);
                    end
                    default: begin uv = 1'b1; an(m16_ay, 32'd16); u.ua = m16_ay; u.upd = 1'b1; fin = 1'b1; end
                endcase
                K_FP: case (ph)
                    5'd0: begin
                        go = (fgen && !fsoft && !fctl && !fmm && !fp_serial) || (drained && fp_idle);
                        nph = fgen ? 5'd1 : op[8:6] == 3'd4 ? 5'd20 : op[8:6] == 3'd5 ? 5'd24 : op[5:3] == 3'd1 || (op[5:3] == 3'd7 && op[2:0] >= 3'd2) ? 5'd15 : 5'd14;
                    end
                    // An operand, or registers
                    5'd1: if (fmm && fc[11]) begin uv = 1'b1; move(S_REG, {2'b00, fc[6:4]}, TMP); end else begin go = 1'b1; nph = 5'd2; end
                    5'd2: go = drained || !(fmm && fc[11]);
                    5'd3: begin go = 1'b1; nph = 5'd11; end
                    5'd11: begin go = 1'b1; nph = fsoft && !freg && !fimm && (fin_mem || fout) ? 5'd9 : 5'd4; end
                    5'd9: begin uv = 1'b1; f_at(mad); move(S_AG, 5'd0, T1); nph = 5'd4; end               // its address for the frame
                    5'd4:
                        if (fimm && (fin_mem || fctl)) begin go = 1'b1; nph = 5'd8; end                        // two words come through the queue
                        else if (fmask == 0) begin go = 1'b1; nph = 5'd5; end
                        else begin
                            uv = 1'b1; nph = fend ? 5'd5 : 5'd4; u.sz = fsz; u.wl = 1'b1; u.op = A_MOVE; u.imm = {14'd0, fout ? fwd : 2'd0, fc};
                            if (!freg) f_at(mad);
                            if (fin_mem || ((fctl || fmm) && !fc[13])) begin
                                u.a = freg ? S_REG : S_MEM; u.ra = {1'b0, op[3:0]}; u.ld = !freg;
                                u.fk = !flast ? FK_DATA : fctl ? FK_CTL : fmm ? FK_RAW : fsoft ? FK_CAP : FK_GO;
                                if (fctl) u.imm = 32'(fitem); if (fmm) u.imm = {22'd0, fitem, 7'd0};
                            end else if (fsoft || !fc[14] && !fc[15]) begin u.fk = fsoft ? FK_CAP : FK_GO; nph = 5'd5; u.bv = 1'b0; u.disp = '0; end
                            else begin                                 // to memory or an integer register
                                u.op = A_FPU; u.st = !freg; if (fout && fend) u.fk = FK_COMMIT;
                                if (fctl) u.imm = {12'd0, 4'd8, 13'd0, fitem}; if (fmm) u.imm = {12'd0, 2'b01, fwd, 6'd0, fitem, 7'd0};
                                if (freg) begin u.wr = 1'b1; u.rd = {1'b0, op[3:0]}; end
                            end
                        end
                    5'd8: begin uv = 1'b1; move(S_IMM, 5'd0, TMP); u.imm = fimm_v; nph = 5'd10; end
                    5'd10: begin
                        uv = 1'b1; nph = fend ? 5'd5 : 5'd4; u.sz = 2'd2; u.wl = 1'b1; u.a = S_REG; u.ra = TMP; u.imm = fctl ? 32'(fitem) : {16'd0, fc};
                        u.fk = !flast ? FK_DATA : fctl ? FK_CTL : fsoft ? FK_CAP : FK_GO;
                    end
                    5'd5: begin
                        uv = 1'b1; an(op[2:0], predec ? -32'(ftot) : 32'(ftot)); u.ua = op[2:0]; u.upd = (post || predec) && (fc[14] || fc[15]);
                        fin = !fsoft && !(fctl && !fc[13]); nph = fsoft ? 5'd6 : 5'd12;
                    end
                    5'd6: go = drained && fp_idle;                     // software goes on with it
                    5'd12: begin go = drained; nph = 5'd17; end        // the control register is what the next instruction sees
                    // Conditions
                    5'd14: begin
                        uv = 1'b1; fin = 1'b1; u.op = A_FPU; u.sz = 2'd0; u.imm = {12'd0, 4'd13, 11'd0, fc[4:0]}; u.fk = FK_COMMIT; u.tr = T_UNIT;
                        if (op[5:3] == 0) begin u.b = S_REG; u.rb = {2'b00, op[2:0]}; u.wr = 1'b1; u.rd = u.rb; end else begin ea_at('0); u.st = 1'b1; end
                    end
                    5'd15: begin uv = 1'b1; move(S_REG, 5'd0, TMP); u.op = A_FPU; u.imm = {12'd0, 4'd12, 11'd0, fc[4:0]}; u.fk = FK_COMMIT; u.tr = T_UNIT; end
                    5'd16: begin go = drained; nph = op[5:3] == 3'd1 && !t0[0] ? 5'd18 : 5'd17; end
                    5'd17: begin uv = 1'b1; fin = 1'b1; end
                    5'd18: begin uv = 1'b1; u.op = A_ADD; u.sz = 2'd1; u.a = S_IMM; u.imm = 32'hFFFF; u.b = S_REG; u.rb = {2'b00, op[2:0]}; u.wr = 1'b1; u.rd = u.rb; end
                    5'd19: begin uv = 1'b1; move(S_REG, {2'b00, op[2:0]}, TMP); nph = 5'd30; end
                    5'd30: begin go = drained; nph = &t0[15:0] ? 5'd17 : 5'd31; end
                    5'd31: begin uv = 1'b1; fin = 1'b1; jump(S_IMM, 5'd0, {pc, 1'b0} + 32'd4 + 32'(signed'(sx[1]))); end
                    // FSAVE
                    5'd20: go = 1'b1;
                    5'd21: begin uv = 1'b1; f_at(mad); u.op = A_FPU; u.sz = 2'd2; u.st = 1'b1; u.imm = {12'd0, 4'd9, 11'd0, fidx}; nph = fp_frame == 0 || fidx == 5'd24 ? 5'd22 : 5'd21; end
                    5'd22: begin uv = 1'b1; fin = 1'b1; an(op[2:0], -32'(ftot)); u.ua = op[2:0]; u.upd = predec; u.op = A_MOVE; u.fk = FK_FRAME; u.imm = 32'd29; end
                    // FRESTORE
                    5'd24: begin uv = 1'b1; f_at('0); load(2'd2, TMP); end
                    5'd25: go = drained;
                    5'd26: go = 1'b1;
                    5'd27: begin uv = 1'b1; u.fk = FK_FRAME; u.imm = 32'd28; nph = ftot == 7'd4 ? 5'd29 : 5'd28; end
                    5'd28: begin uv = 1'b1; f_at(mad); u.op = A_MOVE; u.sz = 2'd2; u.wl = 1'b1; u.a = S_MEM; u.ld = 1'b1; u.fk = FK_FRAME; u.imm = 32'(fidx); nph = fidx == 5'd24 ? 5'd29 : 5'd28; end
                    5'd29: begin uv = 1'b1; nph = 5'd12; an(op[2:0], 32'(ftot)); u.ua = op[2:0]; u.upd = post; u.fk = FK_FRAME; u.imm = t0[31:24] == 0 ? 32'd30 : 32'd31; end
                    default: ;
                endcase
                K_START: begin
                    uv = 1'b1;
                    if (ph == 0) begin load(2'd2, 5'd15); end
                    else begin u.disp = 32'd4; jump(S_MEM, 5'd0, 32'd0); u.ld = 1'b1; fin = 1'b1; end
                end
                K_EXC: case (ph)
                    5'd0: begin go = drained; nph = fmt == 4'd7 ? 5'd2 : fmt == 4'd2 || fmt == 4'd3 ? 5'd15 : 5'd16; end
                    5'd1: ;
                    5'd15: begin uv = 1'b1; push(2'd2, eat); end
                    5'd16: begin uv = 1'b1; push(2'd1, {16'd0, fmt, 2'b00, vec, 2'b00}); end
                    5'd17: begin uv = 1'b1; push(2'd2, {epc, 1'b0}); end
                    5'd18: begin uv = 1'b1; push(2'd1, {16'd0, osr}); nph = irq_x && m ? 5'd19 : 5'd20; end
                    5'd19: begin go = drained; nph = 5'd16; end        // and a second frame on the interrupt stack
                    5'd20: begin uv = 1'b1; fin = 1'b1; jump(S_MEM, 5'd0, 32'd0); u.ld = 1'b1; u.disp = vbr + {22'd0, vec, 2'b00}; end
                    default: begin uv = 1'b1; push(2'd2, fw); if (ph == 5'd14) nph = 5'd16; end
                endcase
                default: ;
            endcase
            default: ;
        endcase
        ulast = fin || s == S_FETCH;
    end
    // Going back into the window
    logic mdst;                                                        // MOVE: EAT is the destination
    assign put = s == S_PUT;
    assign put_op = k == K_MOVE ? (put_step ? (mdst ? {op[15:12], 6'o72, op[5:0]} : op) : mdst ? {op[15:12], 6'o72, op[5:0]} : {op[15:6], 6'o27}) : {op[15:6], 6'o27};
    logic mmem;                                                        // MOVE: the source is in TMP
    assign put_step = mmem && op[8:7] != 0; assign put_eat = mdst || !put_step;
    for (genvar i = 0; i < 3; i++) begin : operands
        assign put_x[i] = sx[i];
    end

    logic [31:0] usp_n, msp_n, isp_n; logic want_ea; logic [31:1] epc_i, starved_q; wire [31:1] ipc_r = rpc;
    task automatic new_sr(input logic [15:0] v);                         // with the stack pointer that belongs to it
        a7_we <= 1'b1;
        a7_d <= !v[13] ? usp_n : v[12] ? msp_n : isp_n;
        usp <= usp_n; msp <= msp_n; isp <= isp_n;
        tr <= v[15:14]; sup <= v[13]; m <= v[12]; im <= v[10:8];
    endtask
    assign usp_n = sup ? usp : a7; assign msp_n = sup && m ? a7 : msp; assign isp_n = sup && !m ? a7 : isp;
    task automatic except(input logic [7:0] v, input logic [3:0] f, input logic [31:1] p);
        s <= S_RUN; k <= K_EXC; ph <= '0; vec <= v; fmt <= f; epc <= p; irq_x <= 1'b0; in_exc <= 1'b1;
    endtask
    kind_t kd; assign kd = kind(op);
    wire dn = op[5:3] == 0, imm = op[5:0] == 6'o74;
    wire [15:0] sr_imm = op[11:9] == 0 ? sr | sx[0] : op[11:9] == 1 ? sr & sx[0] : sr ^ sx[0];
    logic [6:0] rcount;
    task automatic words(input logic [1:0] n, input logic ea, input logic [5:0] mode, input logic [1:0] sz, input state_t then);
        npre <= n; pi <= '0; em <= mode; esz <= sz; er <= then; s <= n != 0 ? S_PRE : ea ? S_EA : then; want_ea <= ea;
    endtask
    always_ff @(posedge clk) begin
        a7_we <= 1'b0; ccr_we <= 1'b0; fp_taken <= 1'b0; ic_clear <= 1'b0; ipl_q <= ipl; reset_out <= 1'b0;
        if (ipl == 3'd7 && ipl_q != 3'd7) nmi <= 1'b1;
        if (cmd && cmd_done) begin cmd <= 1'b0; if (cmd_op == C_PTESTR || cmd_op == C_PTESTW) mmusr <= cmd_sr; end
        // Trace: what was on when the instruction began.
        if (issued) begin tmode <= tr; ipc <= pc; end
        if (retired) begin tr_due <= tmode[1] || (tmode[0] && retired_jump) || tr_after; tmode <= '0; tr_after <= 1'b0; in_exc <= 1'b0; if (!tr_after) eat <= {ipc, 1'b0}; else eat <= {epc_i, 1'b0}; end
        if (pop) begin nw <= nw + 4'd1; wpc <= wpc + 31'd1; end
        case (s)
            S_IDLE:
                if (start) begin s <= S_OP; op <= start_op; nw <= 4'd1; wpc <= pc + 31'd1; end
                else if (idle && !halted) begin
                    if (exc_p) begin s <= S_RUN; k <= K_EXC; ph <= '0; exc_p <= 1'b0; in_exc <= 1'b1; end
                    else if (tr_due) begin except(8'd9, 4'd2, rpc); tr_due <= 1'b0; end
                    else if (irq) begin
                        except(8'd24 + (nmi ? 8'd7 : 8'(ipl_q)), 4'd0, rpc); irq_x <= 1'b1; lvl <= nmi ? 3'd7 : ipl_q; nmi <= 1'b0;
                    end else if (starved) begin
                        except(8'd2, 4'd7, rpc); eat <= {starved_at, 1'b0}; eea <= {starved_at, 1'b0}; essw <= {13'h00A0, sup, 2'b10}; ewb <= '0; ewd <= '0;
                    end
                end
            S_OP: begin
                k <= kd; ph <= '0; mask <= '0; mad <= op[5:3] != 3'd4 ? 32'd0 : op[6] ? -32'd4 : -32'd2; mdst <= 1'b0; mmem <= 1'b0; copied <= 1'b0; s <= S_RUN;
                if (!sup && (kd inside {K_MOVES, K_TOSR, K_IMMSR, K_FROMSR, K_USP, K_RESET, K_STOP, K_RTE, K_MOVEC, K_MMU, K_CACHE} || (kd inside {K_LINEF, K_FP} && op[8:7] == 2'b10 && op[11:9] != 0)) &&
                    !(kd == K_TOSR && !op[9]) && !(kd == K_IMMSR && !op[6]) && !(kd == K_FROMSR && op[9])) except(8'd8, 4'd0, pc);
                else case (kd)
                    K_ILL, K_BKPT: except(8'd4, 4'd0, pc);
                    K_LINEA: except(8'd10, 4'd0, pc);
                    K_LINEF: except(8'd11, 4'd0, pc);
                    K_TRAP: begin except({4'h2, op[3:0]}, 4'd0, pc + 31'd1); tr_after <= tmode[1]; epc_i <= pc; end
                    K_FAST: words(op[15:12] == 4'h0 ? (op[8] ? 2'd0 : op[11:8] == 4'h8 || op[7:6] != 2'd2 ? 2'd1 : 2'd2) : op[15:7] == 9'b0100_1100_0 ? 2'd1 : 2'd0, 1'b1, op[5:0], 2'd2, S_PUT);
                    K_MOVE: begin
                        esz <= op[13:12] == 2'd1 ? 2'd0 : op[13:12] == 2'd3 ? 2'd1 : 2'd2;
                        mmem <= op[5:4] != 0 && !imm;
                        if (op[5:4] == 0) s <= S_MDST;
                        else if (imm) words(op[13:12] == 2'd2 ? 2'd2 : 2'd1, 1'b0, op[5:0], op[13:12] == 2'd1 ? 2'd0 : op[13:12] == 2'd3 ? 2'd1 : 2'd2, S_MDST);
                        else words(2'd0, 1'b1, op[5:0], op[13:12] == 2'd1 ? 2'd0 : op[13:12] == 2'd3 ? 2'd1 : 2'd2, op[8:7] == 0 ? S_PUT : S_MLOAD);
                    end
                    K_MOVEP, K_MOVEC, K_PACK: words(2'd1, 1'b0, op[5:0], 2'd2, S_RUN);
                    K_CHK2: words(2'd1, 1'b1, op[5:0], op[10:9], S_RUN);
                    K_CAS: words(2'd1, 1'b1, op[5:0], op[10:9] - 2'd1, S_RUN);
                    K_CAS2: words(2'd2, 1'b0, op[5:0], op[10:9] - 2'd1, S_RUN);
                    K_MOVES: words(2'd1, 1'b1, op[5:0], op[7:6], S_RUN);
                    K_IMMSR, K_STOP: words(2'd1, 1'b0, op[5:0], 2'd1, S_RUN);
                    K_FROMSR: words(2'd0, !dn, op[5:0], 2'd1, S_RUN);
                    K_TOSR: words(2'(imm), !dn && !imm, op[5:0], 2'd1, S_RUN);
                    K_LINKL: words(2'd2, 1'b0, op[5:0], 2'd2, S_RUN);
                    K_MOVEM: words(op[5:3] == 3'd5 ? 2'd2 : 2'd1, !near, op[5:0], 2'd2, S_RUN);
                    K_TRAPCC: words(op[15:12] == 4'h4 || op[2:0] == 3'd4 ? 2'd0 : op[2:0] == 3'd2 ? 2'd1 : 2'd2, 1'b0, op[5:0], 2'd2, S_RUN);
                    K_BF: words(2'd1, !dn, op[5:0], 2'd2, S_RUN);
                    K_MOVE16: words(op[5] ? 2'd1 : 2'd2, 1'b0, op[5:0], 2'd2, S_RUN);
                    K_FP: if (op[8:6] == 3'd1) words(op[5:3] == 3'd1 || op[5:0] == 6'o72 ? 2'd2 : op[5:0] == 6'o73 ? 2'd3 : 2'd1, 1'b0, op[5:0], 2'd0, S_RUN);
                          else if (op[8:6] == 3'd0) words(2'd1, 1'b0, op[5:0], 2'd2, S_RUN);
                          else words(2'd0, !(op[5:3] inside {3'd2, 3'd3, 3'd4}), op[5:0], 2'd2, S_RUN);
                    default: ;
                endcase
            end
            S_PRE: if (pop) begin
                sx[pi] <= word; if (pi == 0) mask <= word; else mad <= 32'(signed'(word)); pi <= pi + 2'd1; if (pi + 2'd1 == npre) s <= want_ea ? S_EA : er; end
            // An address into EAT; then to er.
            S_EA: begin
                xpc <= wpc; od <= '0; bd <= 32'(signed'(word)); xw <= word;
                case (em[5:3])
                    3'd2, 3'd3, 3'd4: begin bd <= '0; s <= S_EAU; end
                    3'd5: if (pop) s <= S_EAU;
                    default: if (pop) begin
                        if (idx) begin
                            if (!word[8]) begin bd <= 32'(signed'(word[7:0])); s <= em[3] ? S_EAP : S_EAU; end
                            else begin bd <= '0; s <= word[5] ? S_BD : word[2:0] != 0 && word[1] ? S_OD : em[3] && !word[7] ? S_EAP : S_EAU; end
                        end else s <= em[2:0] == 3'd0 ? S_EAU : em[2:0] == 3'd1 ? S_EAL : S_EAP;
                    end
                endcase
            end
            S_EAL: if (pop) begin bd <= {bd[15:0], word}; s <= S_EAU; end
            S_BD: if (pop) begin bd <= 32'(signed'(word)); s <= xw[4] ? S_BDL : xw[1] ? S_OD : em[3] && !xw[7] ? S_EAP : S_EAU; end
            S_BDL: if (pop) begin bd <= {bd[15:0], word}; s <= xw[1] ? S_OD : em[3] && !xw[7] ? S_EAP : S_EAU; end
            S_OD: if (pop) begin od <= 32'(signed'(word)); s <= xw[0] ? S_ODL : em[3] && !xw[7] ? S_EAP : S_EAU; end
            S_ODL: if (pop) begin od <= {od[15:0], word}; s <= em[3] && !xw[7] ? S_EAP : S_EAU; end
            S_EAP: begin bd <= bd + {xpc, 1'b0}; s <= S_EAU; end
            S_EAU: if (uack) s <= ind ? S_EAU2 : er;
            S_EAU2: if (uack) s <= er;
            // MOVE: the operand, then the other address.
            S_MLOAD: if (uack) s <= S_MDST;
            S_MDST: begin
                pi <= '0;
                if (op[8:6] == 3'd6) begin mdst <= 1'b1; em <= {op[8:6], op[11:9]}; er <= S_PUT; s <= S_EA; end
                else begin npre <= ea_words({op[8:6], op[11:9]}, 1'b0); s <= ea_words({op[8:6], op[11:9]}, 1'b0) == 0 ? S_PUT : S_MWORD; end
            end
            S_MWORD: if (pop) begin sx[pi] <= word; pi <= pi + 2'd1; if (pi + 2'd1 == npre) s <= S_PUT; end
            S_PUT: s <= S_IDLE;
            S_FETCH: ;                                                 // until the flush
            S_RUN: begin
                if (uack && fin) s <= S_IDLE;
                if (uack || go) ph <= nph;
                case (k)
                    K_IMMSR: if (go) begin if (op[6]) new_sr(sr_imm); ccr_we <= 1'b1; ccr_d <= sr_imm[4:0]; end
                    K_TOSR: if (go) begin if (op[9]) new_sr(t0[15:0]); ccr_we <= 1'b1; ccr_d <= t0[4:0]; end
                    K_MOVEM: if (uack && u.a == S_AG && ph == 0 && op[10]) copied <= 1'b1;
                    else if (uack && !u.probe && ph != 5'd4 && !(u.a == S_AG)) begin
                        mask <= mask & (mask - 16'd1); mad <= predec ? mad - (op[6] ? 32'd4 : 32'd2) : mad + (op[6] ? 32'd4 : 32'd2);
                    end
                    K_USP: if (go) usp <= t0;
                    K_RESET: if (go) begin
                        reset_out <= 1'b1; rcount <= rcount + 7'd1; ph <= rcount == '1 ? 5'd31 : 5'd1;
                    end
                    K_STOP: if (go && ph == 0) begin new_sr(sx[0]); ccr_we <= 1'b1; ccr_d <= sx[0][4:0]; end
                    K_RTE: if (go) case (ph)
                        5'd3:
                            if (t2[15:12] inside {4'd0, 4'd1, 4'd2, 4'd3, 4'd7}) begin
                                a7_we <= 1'b1; a7_d <= a7 + (t2[15:12] <= 4'd1 ? 32'd8 : t2[15:12] == 4'd7 ? 32'd60 : 32'd12); ph <= 5'd7;
                            end else except(8'd14, 4'd0, pc);
                        5'd7: ph <= 5'd4;
                        5'd4: begin new_sr(t0[15:0]); ccr_we <= 1'b1; ccr_d <= t0[4:0]; end
                        default: ;
                    endcase
                    K_RTR: if (go) begin ccr_we <= 1'b1; ccr_d <= t0[4:0]; end
                    K_MOVEC: begin
                        if (ph == 0 && !cr_ok) except(8'd4, 4'd0, pc);
                        if (ph == 5'd1 && go) begin
                            case (sx[0][11:0])
                                12'h000: sfc <= t0[2:0]; 12'h001: dfc <= t0[2:0];
                                12'h002: begin
                                    cacr <= {t0[31], 15'd0, t0[15], 15'd0}; ic_clear <= t0[15] != cacr[15];
                                    if (cacr[31] && !t0[31]) begin cmd <= 1'b1; cmd_op <= C_PUSH; cmd_scope <= 2'd3; end
                                end
                                12'h003: tc <= {t0[15:14], 14'd0};
                                12'h004: itt0 <= t0 & 32'hFFFFE364; 12'h005: itt1 <= t0 & 32'hFFFFE364; 12'h006: dtt0 <= t0 & 32'hFFFFE364; 12'h007: dtt1 <= t0 & 32'hFFFFE364;
                                12'h800: usp <= t0; 12'h801: vbr <= t0; 12'h805: mmusr <= t0;
                                12'h803: if (m) begin a7_we <= 1'b1; a7_d <= t0; end else msp <= t0;
                                12'h804: if (!m) begin a7_we <= 1'b1; a7_d <= t0; end else isp <= t0;
                                12'h806: urp <= {t0[31:9], 9'd0}; 12'h807: srp <= {t0[31:9], 9'd0};
                                default: ;
                            endcase
                            if (sx[0][11:0] inside {12'h003, 12'h004, 12'h005, 12'h006, 12'h007, 12'h806, 12'h807}) begin cmd <= 1'b1; cmd_op <= C_FLUSHV; ic_clear <= 1'b1; end
                        end
                    end
                    K_BF: begin
                        if (ph == 0) begin bo <= {27'd0, sx[0][10:6]}; bw <= sx[0][4:0] == 0 ? 6'd32 : {1'b0, sx[0][4:0]}; end
                        if (ph == 5'd2 && go) begin
                            if (sx[0][11]) bo <= t0;
                            if (sx[0][5]) bw <= t1[4:0] == 0 ? 6'd32 : {1'b0, t1[4:0]};
                        end
                    end
                    K_MMU: if (ph == 5'd1 && go) begin
                        cmd <= 1'b1; cmd_at <= t0; cmd_s <= dfc[2]; cmd_scope <= {1'b0, dfc[1:0] == 2'd2}; cmd_op <= !op[6] ? C_FLUSHV : op[5] ? C_PTESTR : C_PTESTW; ic_clear <= !op[6];
                    end
                    K_CACHE: if (ph == 5'd1 && go) begin
                        cmd <= op[6]; cmd_at <= t0; cmd_scope <= op[4:3]; cmd_op <= op[5] ? C_PUSH : C_INV; ic_clear <= op[7];
                    end
                    K_FP: begin
                        if (uack && ph inside {5'd4, 5'd10, 5'd21, 5'd28}) begin
                            mad <= mad + 32'd4; fidx <= fidx + 5'd1; fwd <= flast ? 2'd0 : fwd + 2'd1; if (flast) fmask <= fmask & (fmask - 8'd1);
                        end
                        if (go) case (ph)
                            5'd0:
                                if (fp_pend && (fgen || fcond)) begin except(fp_vec, 4'd0, pc); fp_taken <= 1'b1; end
                                else if (fgen && fbad) except(8'd11, 4'd0, pc);
                                else begin
                                    fwd <= '0;
                                    if (fgen ? !freg && !fnear && !fimm && (fc[14] || fc[15]) && !(fc[15:13] == 3'd2 && ff == 3'd7) : nph == 5'd14 && op[5:3] != 0) words(2'd0, 1'b1, op[5:0], fgen ? 2'd2 : 2'd0, S_RUN);
                                end
                            5'd2: begin
                                // The lowest bit goes first, to or from the lowest address: FP0, or FPCR.
                                for (int i = 0; i < 8; i++) fmask[i] <= fctl ? (i < 3 && (ff[2 - (i & 3) & 3] || (ff == 0 && i == 2))) : fmm ? (fc[12] ? flist[7 - i] : flist[i]) : i == 0;
                                fper <= fctl ? 2'd1 : fmm ? 2'd3 : flong[1:0];
                            end
                            5'd3: ftot <= fctl ? {1'b0, fbits, 2'b00} : fmm ? {1'b0, fbits, 2'b00} + {fbits, 3'b000} : fsz == 2'd0 ? 7'd1 + 7'(op[2:0] == 3'd7) : fsz == 2'd1 ? 7'd2 : {2'b00, flong, 2'b00};
                            5'd11: mad <= predec ? -32'(ftot) : 32'd0;
                            5'd4: if (fimm && (fin_mem || fctl)) begin s <= S_PRE; er <= S_RUN; want_ea <= 1'b0; pi <= 2'd1; npre <= fsz == 2'd2 ? 2'd3 : 2'd2; end
                            5'd6: begin
                                if (fpacked) except(8'd55, fout ? 4'd3 : 4'd0, npc); else except(8'd11, 4'd2, npc);
                                eat <= !freg && !fimm && (fin_mem || fout) ? t1 : 32'd0; tr_after <= tmode[1]; epc_i <= pc;
                            end
                            5'd16: if (op[5:3] != 3'd1 && t0[0]) begin except(8'd7, 4'd2, npc); eat <= {pc, 1'b0}; tr_after <= tmode[1]; epc_i <= pc; end
                            5'd20: begin
                                fidx <= fp_frame == 2'd1 ? 5'd12 : 5'd0; ftot <= fp_frame == 2'd0 ? 7'd4 : fp_frame == 2'd1 ? 7'd52 : 7'd100;
                                mad <= !predec ? 32'd0 : fp_frame == 2'd0 ? -32'd4 : fp_frame == 2'd1 ? -32'd52 : -32'd100;
                            end
                            5'd26: begin
                                ftot <= t0[31:24] == 0 ? 7'd4 : 7'(t0[22:16]) + 7'd4; fidx <= 5'd25 - t0[22:18]; mad <= 32'd4;
                                if (t0[31:24] != 0 && !(t0[31:25] == 7'h20 && t0[23:16] inside {8'h00, 8'h28, 8'h30, 8'h60})) except(8'd14, 4'd0, pc);
                            end
                            default: ;
                        endcase
                    end
                    K_EXC: if (go) begin
                        if (ph == 5'd0) begin
                            osr <= sr; new_sr({2'b00, 1'b1, m, 1'b0, irq_x ? lvl : im, 8'd0});
                        end
                        if (ph == 5'd19) begin osr <= {2'b00, 1'b1, 1'b1, 1'b0, im, osr[7:0]}; fmt <= 4'd1; irq_x <= 1'b0; new_sr({3'b001, 1'b0, 1'b0, im, 8'd0}); end
                    end
                    default: ;
                endcase
            end
            default: s <= S_IDLE;
        endcase
        // The next word cannot be had, or it is where the branch cache thought that a branch ends.
        if (s inside {S_PRE, S_EA, S_EAL, S_BD, S_BDL, S_OD, S_ODL, S_MWORD} && !pop && (starved || (word_v && word_bad)) && !(s == S_EA && em[5:3] inside {3'd2, 3'd3, 3'd4})) s <= S_FETCH;
        if (flush) begin
            s <= S_IDLE;
            if (wx != X_NONE && wx != X_AGAIN) begin
                exc_p <= 1'b1; irq_x <= 1'b0; if (in_exc) halted <= 1'b1;
                epc <= wx_npc; eat <= {ipc_r, 1'b0}; fmt <= 4'd2; tr_due <= 1'b0; tmode <= '0; tr_after <= tmode[1]; epc_i <= rpc;
                case (wx)
                    X_DATA, X_FETCH: begin
                        vec <= 8'd2; fmt <= 4'd7; tr_after <= 1'b0;
                        epc <= wx_done ? wx_npc : rpc;
                        eat <= wx == X_FETCH ? {starved_q, 1'b0} : wx_at; eea <= wx == X_FETCH ? {starved_q, 1'b0} : wx_at;
                        essw <= wx == X_FETCH ? {13'h00A0, sup, 2'b10} : wx_ssw;
                        ewb <= wx_done ? {1'b1, wx_ssw[6:0]} : 8'd0; ewd <= wx_data;
                    end
                    X_ODD: begin vec <= 8'd3; epc <= rpc; eat <= {wx_npc, 1'b0}; tr_after <= 1'b0; end
                    X_DIV0: vec <= 8'd5;
                    X_CHK: vec <= 8'd6;
                    X_FP: begin vec <= fp_pend ? fp_vec : 8'd48; fmt <= 4'd0; epc <= rpc; tr_after <= 1'b0; fp_taken <= 1'b1; end   // before the instruction
                    default: vec <= 8'd7;
                endcase
            end
        end
        if (rst) begin
            s <= S_RUN; k <= K_START; ph <= '0; halted <= 1'b0; exc_p <= 1'b0; tr_due <= 1'b0; tr_after <= 1'b0; in_exc <= 1'b1; nmi <= 1'b0; tmode <= '0; irq_x <= 1'b0; cmd <= 1'b0; nw <= 4'd1; rcount <= '0; fp_taken <= 1'b0;
            tr <= '0; sup <= 1'b1; m <= 1'b0; im <= 3'd7; vbr <= '0; cacr <= '0; tc <= '0; itt0 <= '0; itt1 <= '0; dtt0 <= '0; dtt1 <= '0; sfc <= '0; dfc <= '0;
        end
    end
    always_ff @(posedge clk) if (starved) starved_q <= starved_at;
endmodule

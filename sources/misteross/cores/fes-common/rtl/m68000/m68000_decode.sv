// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: opcode decoder.
//
// Maps an opcode to the steps that execute it and to the operand selects that
// stay constant while it runs. Anything the 68000 does not define ends up as
// V_ILL.
module m68000_decode
    import m68000_pkg::*;
(
    input  logic [15:0] ir,
    output dec_t        d
);
    // ------------------------------------------------ effective address class
    wire [2:0] mode = ir[5:3];
    wire [2:0] rn   = ir[2:0];

    wire ea_dn  = mode == 3'd0;
    wire ea_an  = mode == 3'd1;
    wire ea_ind = mode == 3'd2;
    wire ea_pi  = mode == 3'd3;
    wire ea_pd  = mode == 3'd4;
    wire ea_d16 = mode == 3'd5;
    wire ea_xn  = mode == 3'd6;
    wire ea_absw = mode == 3'd7 && rn == 3'd0;
    wire ea_absl = mode == 3'd7 && rn == 3'd1;
    wire ea_pcd  = mode == 3'd7 && rn == 3'd2;
    wire ea_pcx  = mode == 3'd7 && rn == 3'd3;
    wire ea_imm  = mode == 3'd7 && rn == 3'd4;

    wire ea_memalt  = ea_ind | ea_pi | ea_pd | ea_d16 | ea_xn | ea_absw | ea_absl;
    wire ea_mem     = ea_memalt | ea_pcd | ea_pcx;          // operand is in memory
    wire ea_data    = ea_dn | ea_mem | ea_imm;
    wire ea_dataalt = ea_dn | ea_memalt;
    wire ea_ctrlalt = ea_ind | ea_d16 | ea_xn | ea_absw | ea_absl;
    wire ea_ctrl    = ea_ctrlalt | ea_pcd | ea_pcx;

    // steps that read the operand, for word (or byte) and long
    uaddr_t eaw, eal;
    always_comb begin
        eaw = U_EX;
        eal = U_EX;
        if (ea_ind | ea_pi)      begin eaw = U_AIW;  eal = U_AIL;  end
        else if (ea_pd)          begin eaw = U_PDW;  eal = U_PDL;  end
        else if (ea_d16 | ea_pcd) begin eaw = U_D16; eal = U_D16;  end
        else if (ea_xn | ea_pcx) begin eaw = U_XN;   eal = U_XN;   end
        else if (ea_absw)        begin eaw = U_ABSW; eal = U_ABSW; end
        else if (ea_absl)        begin eaw = U_ABSH; eal = U_ABSH; end
    end
    // steps that only form the address; (An) needs none
    wire uaddr_t eaa = (ea_ind | ea_pi | ea_pd) ? U_EX : eaw;

    wire [1:0] ss   = ir[7:6];
    wire       sl   = ss == SZ_L;
    wire       srcm = ea_mem;

    // MOVE destination
    wire [2:0] dmode = ir[8:6];
    wire [2:0] dreg  = ir[11:9];

    asel_t eas;     // the operand as ALU input A
    bsel_t ebs;     // and as input B
    always_comb begin
        eas = srcm ? AS_M : ea_imm ? AS_I : AS_RY;
        ebs = srcm ? BS_M : ea_imm ? BS_I : BS_RY;
    end

    aluop_t shop;
    wire [1:0] shtype = (ss == 2'b11) ? ir[10:9] : ir[4:3];
    always_comb begin
        case ({ir[8], shtype})
        3'b000: shop = A_ASR;
        3'b001: shop = A_LSR;
        3'b010: shop = A_ROXR;
        3'b011: shop = A_ROR;
        3'b100: shop = A_ASL;
        3'b101: shop = A_LSL;
        3'b110: shop = A_ROXL;
        default: shop = A_ROL;
        endcase
    end

    logic ok;       // opcode exists
    logic rd;       // starts by reading the effective address operand

    always_comb begin
        ok         = 1'b0;
        rd         = 1'b0;
        d          = '0;
        d.entry    = U_EX;
        d.eastep   = U_EX;
        d.rdstep   = U_EX;
        d.exstep   = U_ALU0;
        d.size     = ss;
        d.alusize  = ss;
        d.as       = eas;
        d.bs       = ebs;
        d.op       = A_MOVENF;
        d.dst      = D_NONE;
        d.rya      = ea_an;
        d.pcrel    = ea_pcd | ea_pcx;
        d.postinc  = ea_pi;
        d.vec      = V_ILL;

        case (ir[15:12])
        // ----------------------------------------- immediates, bits, MOVEP
        4'h0: begin
            if (ir[8] && ea_an) begin                               // MOVEP
                ok = 1'b1;
                d.size = SZ_B; d.alusize = ir[6] ? SZ_L : SZ_W;
                d.entry = ir[7] ? U_MPW : U_MPR;
                d.as = ir[7] ? AS_RX : AS_M; d.dst = ir[7] ? D_NONE : D_RX;
            end else if (ir[8] || ir[11:9] == 3'd4) begin           // BTST BCHG BCLR BSET
                ok = (ss == 2'b00) ? (ea_data && (ir[8] || !ea_imm)) : ea_dataalt;
                d.size = SZ_B; d.alusize = ea_dn ? SZ_L : SZ_B;
                d.as = ir[8] ? AS_RX : AS_I;
                case (ss)
                2'b00:   d.op = A_BTST;
                2'b01:   d.op = A_BCHG;
                2'b10:   d.op = A_BCLR;
                default: d.op = A_BSET;
                endcase
                d.dst = (ss == 2'b00) ? D_NONE : D_RY;
                if (srcm)              d.exstep = (ss == 2'b00) ? U_ALU0 : U_RMWW;
                else if (ss == 2'b00)  d.exstep = U_ALU1;
                else                   d.exstep = (ss == 2'b10) ? U_BCLR : U_BIT;
                d.eastep = eaw; d.rdstep = U_RDW;
                d.entry = (!ir[8] || ea_imm) ? U_IMW : U_EA;
            end else begin                                          // ORI ANDI SUBI ADDI EORI CMPI
                ok = ea_dataalt && ss != 2'b11 && ir[11:9] != 3'd7;
                d.as = AS_I;
                case (ir[11:9])
                3'd0:    d.op = A_OR;
                3'd1:    d.op = A_AND;
                3'd2:    d.op = A_SUB;
                3'd3:    d.op = A_ADD;
                3'd5:    d.op = A_EOR;
                default: d.op = A_CMP;
                endcase
                d.dst = (ir[11:9] == 3'd6) ? D_NONE : D_RY;
                if (ir[11:9] == 3'd6)  d.exstep = (sl && !srcm) ? U_ALU1 : U_ALU0;
                else if (srcm)         d.exstep = sl ? U_RMWL : U_RMWW;
                else                   d.exstep = sl ? U_ALU2 : U_ALU0;
                d.eastep = sl ? eal : eaw; d.rdstep = sl ? U_RDL : U_RDW;
                d.entry = sl ? U_IMH : U_IMW;
                if (ea_imm && !ss[1] && (ir[11:9] == 3'd0 || ir[11:9] == 3'd1 || ir[11:9] == 3'd5)) begin
                    ok = 1'b1;                                      // to CCR or SR
                    d.bs = BS_SR; d.alusize = SZ_W; d.dst = D_NONE;
                    d.tosr = ss[0]; d.priv = ss[0];
                    d.exstep = U_TOSRI;
                end
            end
        end
        // ------------------------------------------------------------- MOVE
        4'h1, 4'h2, 4'h3: begin
            d.size    = ir[12] ? (ir[13] ? SZ_W : SZ_B) : SZ_L;
            d.alusize = d.size;
            d.op      = A_MOVE;
            ok = (ea_data | (ea_an && !(ir[13:12] == 2'b01)));
            rd = 1'b1;
            d.early = dmode == 3'd3 ||
                      (d.size == SZ_L && !srcm && (dmode == 3'd2 || dmode == 3'd5 || dmode == 3'd6));
            case (dmode)
            3'd0: d.dst = D_RX;
            3'd1: begin                                             // MOVEA
                d.dst = D_RX; d.rxa = 1'b1; d.op = A_MOVENF;
                d.asext = ir[12]; d.alusize = SZ_L;
                if (ir[13:12] == 2'b01) ok = 1'b0;
            end
            3'd2, 3'd3: d.exstep = ir[12] ? U_MVIW : U_MVIL;
            3'd4: d.exstep = ir[12] ? U_MVPW : U_MVPL;
            3'd5: d.exstep = U_MVD16;
            3'd6: d.exstep = U_MVXN;
            default: begin
                if (dreg == 3'd0)      d.exstep = U_MVABSW;
                else if (dreg == 3'd1) d.exstep = srcm ? U_MVMAH : U_MVABSH;
                else                   ok = 1'b0;
            end
            endcase
        end
        // ---------------------------------------------------- miscellaneous
        4'h4: begin
            if (ir[8]) begin
                if (ss == 2'b11) begin                              // LEA
                    ok = ea_ctrl;
                    d.eastep = eaa; d.entry = U_EA;
                    d.exstep = ea_ind ? U_LEAAI : (ea_xn | ea_pcx) ? U_LEAX : U_LEA;
                end else begin                                      // CHK
                    ok = ea_data && ss == 2'b10;
                    d.size = SZ_W; d.alusize = SZ_W; d.bs = BS_RX;
                    d.op = A_CMP;
                    rd = 1'b1; d.exstep = U_CHK;
                end
            end else case (ir[11:9])
            3'd0, 3'd1, 3'd2, 3'd3: begin
                rd = 1'b1;
                if (ss == 2'b11) begin                              // MOVE from SR, to CCR, to SR
                    d.size = SZ_W; d.alusize = SZ_W;
                    case (ir[10:9])
                    2'd0: begin
                        ok = ea_dataalt;
                        d.as = AS_SR; d.dst = D_RY; d.exstep = srcm ? U_RMWW : U_ALU1;
                    end
                    2'd1: ok = 1'b0;
                    default: begin
                        ok = ea_data;
                        d.exstep = U_TOSR; d.tosr = ir[9]; d.priv = ir[9];
                    end
                    endcase
                end else begin                                      // NEGX CLR NEG NOT
                    ok = ea_dataalt;
                    case (ir[10:9])
                    2'd0:    d.op = A_NEGX;
                    2'd1:    d.op = A_CLR;
                    2'd2:    d.op = A_NEG;
                    default: d.op = A_NOT;
                    endcase
                    d.dst = D_RY;
                    if (srcm) d.exstep = sl ? U_RMWL : U_RMWW;
                    else      d.exstep = sl ? U_ALU1 : U_ALU0;
                end
            end
            3'd4: begin
                case (ss)
                2'b00: begin                                        // NBCD
                    ok = ea_dataalt; rd = 1'b1;
                    d.op = A_NBCD; d.dst = D_RY; d.exstep = srcm ? U_RMWW : U_ALU1;
                end
                2'b01: begin                                        // SWAP, PEA
                    ok = ea_dn | ea_ctrl;
                    d.alusize = SZ_L;
                    d.op = A_SWAP; d.dst = D_RY;
                    if (!ea_dn) begin
                        d.eastep = eaa; d.entry = U_EA;
                        d.exstep = ea_ind ? U_PEAAI : (ea_xn | ea_pcx) ? U_PEAX :
                                   (ea_absw | ea_absl) ? U_PEAA : U_PEA;
                    end
                end
                default: begin                                      // EXT, MOVEM to memory
                    ok = ea_dn | ea_ctrlalt | ea_pd;
                    d.size = ir[6] ? SZ_L : SZ_W; d.alusize = d.size;
                    d.op = A_MOVE; d.asext = ir[6]; d.asextb = !ir[6]; d.dst = D_RY;
                    if (!ea_dn) begin
                        d.op = A_MOVENF; d.asext = 1'b0; d.asextb = 1'b0; d.as = AS_MOVEM; d.dst = D_NONE; d.mmstore = 1'b1;
                        d.predec = ea_pd;
                        d.entry = U_MM; d.eastep = eaa;
                        if (ea_pd) d.exstep = ir[6] ? U_MMPL : U_MMPW;
                        else       d.exstep = ir[6] ? U_MMWL : U_MMWW;
                    end
                end
                endcase
            end
            3'd5: begin                                             // TST, TAS
                ok = ea_dataalt; rd = 1'b1;
                d.op = A_MOVE;
                if (ss == 2'b11) begin
                    d.size = SZ_B; d.alusize = SZ_B;
                    d.op = A_TAS; d.dst = D_RY; d.exstep = srcm ? U_TAS : U_ALU0;
                end
            end
            3'd6: begin                                             // MOVEM from memory
                ok = ss[1] && (ea_ctrl | ea_pi);
                d.size = ir[6] ? SZ_L : SZ_W;
                d.as = AS_MOVEM; d.early = ea_pi;
                d.entry = U_MM; d.eastep = eaa;
                d.exstep = ir[6] ? U_MMRL : U_MMRW;
            end
            default: begin
                if (ss[1]) begin                                    // JSR, JMP
                    ok = ea_ctrl;
                    d.entry = ea_ind ? U_JAI : (ea_d16 | ea_pcd) ? U_JD16 :
                              (ea_xn | ea_pcx) ? U_JXN : ea_absw ? U_JABSW : U_JABSH;
                end else if (ss == 2'b01) begin
                    d.size = SZ_W; d.alusize = SZ_L;
                    d.as = AS_RY; d.rya = 1'b1;
                    case (ir[5:3])
                    3'd0, 3'd1: begin                               // TRAP
                        ok = 1'b1; d.exc = 1'b1; d.vec = V_TRAP; d.entry = U_TRAPN;
                    end
                    3'd2: begin ok = 1'b1; d.entry = U_LINK; end
                    3'd3: begin ok = 1'b1; d.entry = U_UNLK; d.as = AS_M; d.dst = D_RY; end
                    3'd4: begin ok = 1'b1; d.priv = 1'b1; d.dst = D_USP; end
                    3'd5: begin ok = 1'b1; d.priv = 1'b1; d.as = AS_USP; d.dst = D_RY; end
                    3'd6: begin
                        ok = 1'b1;
                        case (rn)
                        3'd0:    begin d.priv = 1'b1; d.entry = U_RSTI; end
                        3'd1:    d.exstep = U_FIN;                  // NOP
                        3'd2:    begin d.priv = 1'b1; d.entry = U_STOP; end
                        3'd3:    begin d.priv = 1'b1; d.tosr = 1'b1; d.entry = U_RTR; end // RTE
                        3'd5:    d.entry = U_RTS;
                        3'd6:    d.entry = U_TRAPV;
                        3'd7:    d.entry = U_RTR;
                        default: ok = 1'b0;
                        endcase
                    end
                    default: ok = 1'b0;
                    endcase
                end
            end
            endcase
        end
        // ------------------------------------------- ADDQ, SUBQ, Scc, DBcc
        4'h5: begin
            if (ss != 2'b11) begin
                ok = ea_dataalt | (ea_an && ss != 2'b00);
                rd = 1'b1;
                d.as = AS_QUICK; d.dst = D_RY;
                d.op = ir[8] ? A_SUB : A_ADD;
                if (srcm) d.exstep = sl ? U_RMWL : U_RMWW;
                else      d.exstep = sl ? U_ALU2 : U_ALU0;
                if (ea_an) begin
                    d.op = ir[8] ? A_SUBNF : A_ADDNF;
                    d.alusize = SZ_L; d.exstep = U_ALU2;
                end
            end else if (ea_an) begin                               // DBcc
                ok = 1'b1;
                d.as = AS_ONE; d.bs = BS_RY; d.op = A_SUBNF; d.alusize = SZ_W;
                d.dst = D_RY; d.rya = 1'b0;
                d.entry = U_DBCC;
            end else begin                                          // Scc
                ok = ea_dataalt; rd = 1'b1;
                d.size = SZ_B; d.alusize = SZ_B;
                d.op = A_SCC; d.dst = D_RY; d.exstep = srcm ? U_RMWW : U_SCC;
            end
        end
        4'h6: begin                                                 // Bcc, BRA, BSR
            ok = 1'b1;
            d.entry = (ir[11:8] == 4'd1) ? U_BSR : U_BCC;
        end
        4'h7: begin                                                 // MOVEQ
            ok = !ir[8];
            d.as = AS_MOVEQ; d.op = A_MOVE; d.alusize = SZ_L; d.dst = D_RX;
        end
        // ------------------------------------------------- OR, DIV, SBCD
        // --------------------------------------------- AND, MUL, ABCD, EXG
        4'h8, 4'hC: begin
            if (ss == 2'b11) begin                                  // DIV, MUL
                ok = ea_data; rd = 1'b1;
                d.size = SZ_W; d.alusize = SZ_W;
                d.bs = BS_RX; d.mdsigned = ir[8];
                d.exstep = ir[14] ? U_MUL : U_DIV;
            end else if (ir[8] && (ea_dn | ea_an)) begin
                d.bs = BS_RX; d.dst = D_RX;
                if (ss == 2'b00) begin                              // SBCD, ABCD
                    ok = 1'b1;
                    d.op = ir[14] ? A_ABCD : A_SBCD;
                    d.as = AS_RY; d.rya = 1'b0;
                    d.exstep = U_ALU1;
                    if (ea_an) begin d.as = AS_I; d.bs = BS_M; d.entry = U_ADXW; end
                end else begin                                      // EXG
                    ok = ir[14] && (ss == 2'b01 || ea_an);
                    d.alusize = SZ_L;
                    d.rxa = ss == 2'b01 && ea_an; d.rya = ea_an;
                    d.as = AS_RX; d.bs = BS_RY; d.op = A_BTST;     // Rx <- Ry, Ry <- EA
                    d.entry = U_EXG;
                end
            end else begin                                          // OR, AND
                ok = ir[8] ? ea_memalt : ea_data;
                rd = 1'b1;
                d.op = ir[14] ? A_AND : A_OR;
                if (ir[8]) begin
                    d.as = AS_RX; d.exstep = sl ? U_RMWL : U_RMWW;
                end else begin
                    d.bs = BS_RX; d.dst = D_RX;
                    d.exstep = !sl ? U_ALU0 : srcm ? U_ALU1 : U_ALU2;
                end
            end
        end
        // ------------------------------------ SUB, SUBA, SUBX, ADD, ADDA, ADDX
        4'h9, 4'hD: begin
            if (ss == 2'b11) begin                                  // SUBA, ADDA
                ok = ea_data | ea_an; rd = 1'b1;
                d.size = ir[8] ? SZ_L : SZ_W; d.asext = !ir[8]; d.alusize = SZ_L;
                d.op = ir[14] ? A_ADDNF : A_SUBNF;
                d.bs = BS_RX; d.dst = D_RX; d.rxa = 1'b1;
                d.exstep = (ir[8] && srcm) ? U_ALU1 : U_ALU2;
            end else if (ir[8] && (ea_dn | ea_an)) begin            // SUBX, ADDX
                ok = 1'b1;
                d.op = ir[14] ? A_ADDX : A_SUBX;
                d.as = AS_RY; d.bs = BS_RX; d.dst = D_RX; d.rya = 1'b0;
                d.exstep = sl ? U_ALU2 : U_ALU0;
                if (ea_an) begin
                    d.as = AS_I; d.bs = BS_M; d.entry = sl ? U_ADXL : U_ADXW;
                end
            end else begin                                          // SUB, ADD
                ok = ir[8] ? ea_memalt : (ea_data | (ea_an && ss != 2'b00));
                rd = 1'b1;
                d.op = ir[14] ? A_ADD : A_SUB;
                if (ir[8]) begin
                    d.as = AS_RX; d.exstep = sl ? U_RMWL : U_RMWW;
                end else begin
                    d.bs = BS_RX; d.dst = D_RX;
                    d.exstep = !sl ? U_ALU0 : srcm ? U_ALU1 : U_ALU2;
                end
            end
        end
        // ---------------------------------------------- CMP, CMPA, CMPM, EOR
        4'hB: begin
            d.op = A_CMP; d.bs = BS_RX;
            if (ss == 2'b11) begin                                  // CMPA
                ok = ea_data | ea_an; rd = 1'b1;
                d.size = ir[8] ? SZ_L : SZ_W; d.asext = !ir[8]; d.alusize = SZ_L;
                d.rxa = 1'b1;
                d.exstep = U_ALU1;
            end else if (!ir[8]) begin                              // CMP
                ok = ea_data | (ea_an && ss != 2'b00); rd = 1'b1;
                d.exstep = sl ? U_ALU1 : U_ALU0;
            end else if (ea_an) begin                               // CMPM
                ok = 1'b1;
                d.as = AS_I; d.bs = BS_M; d.entry = sl ? U_CMPML : U_CMPMW;
            end else begin                                          // EOR
                ok = ea_dataalt; rd = 1'b1;
                d.op = A_EOR; d.as = AS_RX; d.bs = ebs; d.dst = D_RY;
                if (srcm) d.exstep = sl ? U_RMWL : U_RMWW;
                else      d.exstep = sl ? U_ALU2 : U_ALU0;
            end
        end
        // ----------------------------------------------------------- shifts
        4'hE: begin
            d.op = shop; d.dst = D_RY; d.bs = BS_M;
            if (ss == 2'b11) begin
                ok = ea_memalt && !ir[11]; rd = 1'b1;
                d.size = SZ_W; d.alusize = SZ_W; d.exstep = U_RMWW;
            end else begin
                ok = 1'b1;
                d.as = ir[5] ? AS_RX : AS_QUICK; d.rya = 1'b0;
                d.entry = sl ? U_SHL : U_SHW;
            end
        end
        4'hA:    d.vec = V_LINEA;
        default: d.vec = V_LINEF;
        endcase

        if (rd) begin
            d.eastep = (d.size == SZ_L) ? eal : eaw;
            d.rdstep = (d.size == SZ_L) ? U_RDL : U_RDW;
            d.entry  = ea_imm ? ((d.size == SZ_L) ? U_IMH : U_IMW) : U_EA;
        end
        if (!ok) begin
            d.exc   = 1'b1;
            d.priv  = 1'b0;
            d.entry = U_TRAPI;
        end
    end
endmodule

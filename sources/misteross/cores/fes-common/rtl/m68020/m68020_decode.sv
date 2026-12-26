// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: opcode to instruction class, operands and clock count.
//
// t is the "cache case" of the timing tables in section 8 of the MC68020 User's
// Manual: every word comes from the instruction cache, memory answers without
// wait states, nothing overlaps. For an instruction that ends in a write, t
// ends where that write starts, three clocks before the manual's number: the
// next instruction runs in parallel with the write. That one rule gives most of
// the manual's "best case" numbers.
module m68020_decode
    import m68020_pkg::*;
#(
    parameter bit M68030 = 1'b0,
    parameter bit COPROCESSOR = 1'b0
) (
    input  logic [15:0] ir,
    output dec_t        d
);
    wire [2:0] mode = ir[5:3], ry = ir[2:0];
    wire dn      = mode == 3'd0;
    wire an      = mode == 3'd1;
    wire m7      = mode == 3'd7;
    wire absl    = m7 && ry <= 3'd1;
    wire pcrel   = m7 && (ry == 3'd2 || ry == 3'd3);
    wire imm     = m7 && ry == 3'd4;
    wire any     = !m7 || ry <= 3'd4;                         // every mode
    wire data    = any && !an;
    wire memalt  = (mode >= 3'd2 && !m7) || absl;             // alterable memory
    wire dalt    = dn || memalt;
    wire alt     = dalt || an;
    wire control = mode == 3'd2 || mode == 3'd5 || mode == 3'd6 || (m7 && ry <= 3'd3);
    wire ctlalt  = control && !pcrel;
    wire [1:0] ss = ir[7:6];
    size_t sz;
    assign sz = size_t'(ss);

    localparam logic [2:0] W3 = 3'd3;
    function automatic logic [6:0] tw(input logic is_reg, input logic [6:0] t_reg, input logic [6:0] t_mem);
        return is_reg ? t_reg : t_mem - {4'd0, W3};
    endfunction

    function automatic void ill();
        d.cls = C_EXC; d.vec = 8'd4; d.eam = E_NONE; d.pre = P_NONE; d.priv = 1'b0; d.t = 7'd20;
    endfunction
    // ALU instruction whose result goes back to its address operand.
    function automatic void rmw(input aluop_t op, input size_t size, input asel_t asel, input logic [6:0] treg,
                                input logic [6:0] tmem);
        d.cls = C_ALU; d.op = op; d.size = size; d.asel = asel; d.eam = E_RMW; d.dst = D_E;
        d.t = tw(dn || an, treg, tmem);
    endfunction

    aluop_t line_op;
    always_comb
        case (ir[15:12])
            4'h8:    line_op = A_OR;
            4'h9:    line_op = A_SUB;
            4'hB:    line_op = ir[8] ? A_EOR : A_CMP;
            4'hC:    line_op = A_AND;
            default: line_op = A_ADD;
        endcase

    always_comb begin
        d = '{cls: C_EXC, op: A_MOVE, size: SZ_L, eam: E_NONE, pre: P_NONE, asel: O_E, bx: 1'b0, bxa: 1'b0,
              dst: D_NONE, asext: 1'b0, priv: 1'b0, vec: 8'd4, t: 7'd20, early: 2'd0, cea: 1'b0, head: 1'b0};
        case (ir[15:12])
        4'h0:
            if (ir[8] && an) begin                                        // MOVEP
                d.cls = C_MOVEP; d.pre = P_WORD; d.size = ir[6] ? SZ_L : SZ_W;
                d.t = ir[7] ? (ir[6] ? 7'd14 : 7'd8) : (ir[6] ? 7'd18 : 7'd12);
            end else if (ir[8] || ir[11:8] == 4'h8) begin                 // bit operations
                if (dn) rmw(A_BTST, SZ_L, ir[8] ? O_X : O_EXT, 7'd4, 7'd4);
                else    rmw(A_BTST, SZ_B, ir[8] ? O_X : O_EXT, 7'd4, 7'd4);
                d.pre = ir[8] ? P_NONE : P_WORD;
                case (ss)
                    2'd0: begin d.op = A_BTST; d.dst = D_NONE; d.eam = E_READ; end
                    2'd1: d.op = A_BCHG;
                    2'd2: d.op = A_BCLR;
                    2'd3: d.op = A_BSET;
                endcase
                if (!(ss == 2'd0 ? data && (ir[8] || !imm) : dalt)) ill();
            end else if (ss == 2'd3) begin
                if (ir[11] == 1'b0) begin
                    if (ir[10:9] != 2'd3) begin                           // CMP2, CHK2
                        d.cls = C_CHK2; d.cea = 1'b1; d.size = size_t'(ir[10:9]); d.pre = P_WORD; d.eam = E_ADDR;
                        d.t = 7'd18;
                        if (!control) ill();
                    end                                                   // CALLM, RTM: see README
                end else if (ir[10:9] != 2'd0) begin
                    d.pre = P_WORD; d.eam = E_ADDR; d.size = size_t'(ir[10:9] - 2'd1);
                    d.cls = C_CAS; d.op = A_CMP; d.cea = 1'b1; d.t = 7'd12;
                    if (ir[5:0] == 6'h3C && ir[10]) begin
                        d.cls = C_CAS2; d.pre = P_LONG; d.eam = E_NONE; d.t = 7'd22;
                    end else if (!memalt) ill();
                end
            end else if (ir[11:8] == 4'hE) begin                          // MOVES
                d.cls = C_MOVES; d.cea = 1'b1; d.size = sz; d.pre = P_WORD; d.eam = E_ADDR; d.priv = 1'b1; d.t = 7'd5;
                if (!memalt) ill();
            end else begin
                case (ir[11:9])
                    3'd0: rmw(A_OR, sz, O_EXT, 7'd2, 7'd4);
                    3'd1: rmw(A_AND, sz, O_EXT, 7'd2, 7'd4);
                    3'd2: rmw(A_SUB, sz, O_EXT, 7'd2, 7'd4);
                    3'd3: rmw(A_ADD, sz, O_EXT, 7'd2, 7'd4);
                    3'd5: rmw(A_EOR, sz, O_EXT, 7'd2, 7'd4);
                    default: rmw(A_CMP, sz, O_EXT, 7'd2, 7'd5);
                endcase
                d.pre = ss == 2'd2 ? P_LONG : P_WORD;
                if (ir[11:9] == 3'd6) begin
                    d.eam = E_READ; d.dst = D_NONE;
                    if (!data || imm) ill();
                end else if (imm && !ss[1] && (ir[11:9] == 3'd0 || ir[11:9] == 3'd1 || ir[11:9] == 3'd5)) begin
                    d.cls = C_TOSR; d.eam = E_NONE; d.priv = ss[0]; d.t = 7'd12;
                end else if (!dalt || ir[11:9] == 3'd7) ill();
            end
        4'h1, 4'h2, 4'h3: begin                                           // MOVE
            d.cls = C_MOVE; d.eam = E_READ;
            d.size = ir[13:12] == 2'd1 ? SZ_B : ir[13:12] == 2'd3 ? SZ_W : SZ_L;
            // Clocks: a write to memory takes one more after a register or an
            // immediate, unless the address is as simple as (An).
            case (ir[8:6])
                3'd0, 3'd1: d.t = 7'd2;
                3'd2, 3'd3: d.t = (dn || an || imm) ? 7'd1 : 7'd0;
                3'd4, 3'd5: d.t = (dn || an || imm) ? 7'd2 : 7'd0;
                default:    d.t = ir[8:6] == 3'd7 && ir[11:9] == 3'd1 ? 7'd4 : 7'd2;
            endcase
            if (!any || (an && d.size == SZ_B) || (ir[8:6] == 3'd1 && d.size == SZ_B) ||
                (ir[8:6] == 3'd7 && ir[11:9] > 3'd1)) ill();
        end
        4'h4:
            if (ir[8]) begin
                if (ss == 2'd3) begin
                    if (ir[11:9] == 3'd4 && dn) rmw(A_EXTB, SZ_L, O_E, 7'd4, 7'd4);
                    else begin
                        d.cls = C_LEA; d.eam = E_ADDR; d.cea = 1'b1; d.t = 7'd2;
                        if (!control) ill();
                    end
                end else begin
                    d.cls = C_CHK; d.op = A_CMP; d.bx = 1'b1; d.eam = E_READ; d.size = ss == 2'd2 ? SZ_W : SZ_L; d.t = 7'd8;
                    if (ss == 2'd1 || !data) ill();
                end
            end else
            casez (ir[11:6])
                6'b000_0??: begin
                    if (ss == 2'd3) begin
                        d.cls = C_FROMSR; d.eam = E_ADDR; d.cea = 1'b1; d.size = SZ_W; d.priv = 1'b1; d.t = tw(dn, 7'd4, 7'd5);
                    end else rmw(A_NEGX, sz, O_E, 7'd2, 7'd4);
                    if (!dalt) ill();
                end
                6'b000_1??: ill();
                6'b001_0??: begin
                    if (ss == 2'd3) begin
                        d.cls = C_FROMSR; d.eam = E_ADDR; d.cea = 1'b1; d.size = SZ_W; d.t = tw(dn, 7'd4, 7'd5);
                    end else begin rmw(A_CLR, sz, O_E, 7'd2, 7'd4); d.eam = E_ADDR; d.cea = 1'b1; end
                    if (!dalt) ill();
                end
                6'b010_0??, 6'b011_0??:
                    if (ss == 2'd3) begin
                        d.cls = C_TOSR; d.eam = E_READ; d.size = SZ_W; d.priv = ir[9]; d.t = ir[9] ? 7'd8 : 7'd4;
                        if (!data) ill();
                    end else begin
                        rmw(ir[9] ? A_NOT : A_NEG, sz, O_E, 7'd2, 7'd4);
                        if (!dalt) ill();
                    end
                6'b100_000:
                    if (an) begin                                         // LINK.L
                        d.cls = C_LINK; d.pre = P_LONG; d.t = 7'd3;
                    end else begin
                        rmw(A_NBCD, SZ_B, O_E, 7'd6, 7'd6);
                        if (!dalt) ill();
                    end
                6'b100_001:
                    if (dn) rmw(A_SWAP, SZ_L, O_E, 7'd4, 7'd4);
                    else if (an) begin d.cls = C_BKPT; d.t = 7'd10; end
                    else begin
                        d.cls = C_PEA; d.eam = E_ADDR; d.cea = 1'b1; d.t = 7'd2;
                        if (!control) ill();
                    end
                6'b100_01?, 6'b110_01?:
                    if (dn && !ir[10]) begin
                        rmw(ir[6] ? A_EXTL : A_EXTW, ir[6] ? SZ_L : SZ_W, O_E, 7'd4, 7'd4);
                    end else begin
                        d.cls = C_MOVEM; d.pre = P_WORD; d.eam = E_ADDR; d.cea = 1'b1; d.size = ir[6] ? SZ_L : SZ_W;
                        d.t = ir[10] ? 7'd7 : 7'd1;
                        if (!(ir[10] ? control || mode == 3'd3 : ctlalt || mode == 3'd4)) ill();
                    end
                6'b101_0??:
                    if (ss == 2'd3) begin
                        if (ir[5:0] == 6'h3C) ill();
                        else if (dn) rmw(A_TAS, SZ_B, O_E, 7'd4, 7'd4);
                        else begin
                            d.cls = C_TAS; d.op = A_TAS; d.size = SZ_B; d.eam = E_ADDR; d.cea = 1'b1; d.t = 7'd9;
                            if (!memalt) ill();
                        end
                    end else begin
                        rmw(A_MOVE, sz, O_E, 7'd2, 7'd5); d.eam = E_READ; d.dst = D_NONE;     // TST
                        if (!any || (an && ss == 2'd0)) ill();
                    end
                6'b110_000: begin
                    d.cls = C_MUL; d.pre = P_WORD; d.eam = E_READ; d.t = 7'd43;
                    if (!data) ill();
                end
                6'b110_001: begin
                    d.cls = C_DIV; d.pre = P_WORD; d.eam = E_READ; d.t = 7'd78;
                    if (!data) ill();
                end
                6'b111_001:
                    case (mode)
                        3'd0, 3'd1: begin d.cls = C_TRAP; d.vec = {4'h2, ir[3:0]}; end
                        3'd2: begin d.cls = C_LINK; d.pre = P_WORD; d.size = SZ_W; d.t = 7'd2; end
                        3'd3: begin d.cls = C_UNLK; d.t = 7'd6; end
                        3'd4, 3'd5: begin d.cls = C_USP; d.priv = 1'b1; d.t = 7'd2; end
                        3'd6:
                            case (ry)
                                3'd0: begin d.cls = C_RESET; d.priv = 1'b1; d.t = 7'd6; end
                                3'd1: begin d.cls = C_NOP; d.t = 7'd2; end
                                3'd2: begin d.cls = C_STOP; d.pre = P_WORD; d.priv = 1'b1; d.t = 7'd8; end
                                3'd3: begin d.cls = C_RTE; d.priv = 1'b1; d.t = 7'd20; end
                                3'd4: begin d.cls = C_RTD; d.pre = P_WORD; d.t = 7'd10; end
                                3'd5: begin d.cls = C_RTS; d.t = 7'd10; end
                                3'd6: begin d.cls = C_TRAPCC; d.vec = 8'd7; d.t = 7'd4; end
                                3'd7: begin d.cls = C_RTR; d.t = 7'd14; end
                            endcase
                        3'd7:
                            if (ry == 3'd2 || ry == 3'd3) begin
                                d.cls = C_MOVEC; d.pre = P_WORD; d.priv = 1'b1; d.t = ry[0] ? 7'd12 : 7'd6;
                            end
                    endcase
                6'b111_010: begin
                    d.cls = C_JSR; d.eam = E_ADDR; d.cea = 1'b1; d.t = 7'd4;
                    if (!control) ill();
                end
                6'b111_011: begin
                    d.cls = C_JMP; d.eam = E_ADDR; d.cea = 1'b1; d.t = 7'd4;
                    if (!control) ill();
                end
                default: ill();
            endcase
        4'h5:
            if (ss == 2'd3) begin
                if (an) begin d.cls = C_DBCC; d.t = 7'd6; end
                else if (m7 && ry >= 3'd2 && ry <= 3'd4) begin            // TRAPcc
                    d.cls = C_TRAPCC; d.vec = 8'd7; d.t = ry == 3'd2 ? 7'd6 : ry == 3'd3 ? 7'd8 : 7'd4;
                    d.pre = ry == 3'd2 ? P_WORD : ry == 3'd3 ? P_LONG : P_NONE;
                end else begin
                    rmw(A_SCC, SZ_B, O_E, 7'd4, 7'd6); d.eam = E_ADDR; d.cea = 1'b1;
                    if (!dalt) ill();
                end
            end else begin
                rmw(ir[8] ? A_SUB : A_ADD, sz, O_Q, 7'd2, 7'd4);
                if (an) begin d.op = ir[8] ? A_SUBNF : A_ADDNF; d.size = SZ_L; end
                if (!alt || (an && ss == 2'd0)) ill();
            end
        4'h6: begin
            d.cls = ir[11:8] == 4'd1 ? C_BSR : C_BCC;
            d.t = ir[11:8] == 4'd1 ? 7'd4 : 7'd6;
        end
        4'h7: begin
            d.cls = C_ALU; d.op = A_MOVE; d.asel = O_Q; d.bx = 1'b1; d.dst = D_X; d.t = 7'd2;
            if (ir[8]) ill();
        end
        4'h8, 4'h9, 4'hB, 4'hC, 4'hD:
            if (ss == 2'd3 && !ir[14] && ir[13:12] == 2'd0 || ss == 2'd3 && ir[15:12] == 4'hC) begin
                // DIVU.W, DIVS.W, MULU.W, MULS.W
                d.cls = ir[14] ? C_MUL : C_DIV; d.eam = E_READ; d.size = SZ_W;
                d.t = ir[14] ? 7'd27 : ir[8] ? 7'd56 : 7'd44;
                if (!data) ill();
            end else if (ss == 2'd3) begin                                // ADDA, SUBA, CMPA
                d.cls = C_ALU; d.eam = E_READ; d.size = ir[8] ? SZ_L : SZ_W; d.asext = !ir[8];
                d.bx = 1'b1; d.bxa = 1'b1;
                d.op = ir[15:12] == 4'hB ? A_CMP : ir[14] ? A_ADDNF : A_SUBNF;
                d.dst = ir[15:12] == 4'hB ? D_NONE : D_XA; d.t = ir[15:12] == 4'hB ? 7'd4 : 7'd2;
                if (!any) ill();
            end else if (!ir[8]) begin                                    // ea,Dn
                d.cls = C_ALU; d.op = line_op; d.eam = E_READ; d.size = sz; d.bx = 1'b1;
                d.dst = ir[15:12] == 4'hB ? D_NONE : D_X; d.t = 7'd2;
                if (!any || (an && (ss == 2'd0 || ir[15:12] == 4'h8 || ir[15:12] == 4'hC))) ill();
            end else if (ir[15:12] == 4'hB) begin
                if (an) begin d.cls = C_TWOMEM; d.op = A_CMP; d.size = sz; d.t = 7'd9; end
                else begin
                    rmw(A_EOR, sz, O_X, 7'd2, 7'd4);
                    if (!dalt) ill();
                end
            end else if (memalt) rmw(line_op, sz, O_X, 7'd2, 7'd4);       // Dn,ea
            else if (dn || an) begin
                d.cls = an ? C_TWOMEM : C_ALU; d.bx = 1'b1; d.asel = O_E; d.dst = D_X; d.size = sz;
                d.eam = an ? E_NONE : E_READ;
                case (ir[15:12])
                    4'h9, 4'hD: begin
                        d.op = ir[14] ? A_ADDX : A_SUBX; d.t = an ? 7'd9 : 7'd2;
                    end
                    4'h8:
                        case (ss)
                            2'd0: begin d.op = A_SBCD; d.t = an ? 7'd13 : 7'd4; end
                            2'd1: begin d.op = A_PACK; d.pre = P_WORD; d.size = SZ_W; d.bx = 1'b0; d.asel = O_EXT; d.t = an ? 7'd10 : 7'd6; end
                            default: begin d.op = A_UNPK; d.pre = P_WORD; d.size = SZ_B; d.bx = 1'b0; d.asel = O_EXT; d.t = an ? 7'd10 : 7'd8; end
                        endcase
                    default:
                        if (ss == 2'd0) begin d.op = A_ABCD; d.t = an ? 7'd13 : 7'd4; end
                        else begin
                            d.cls = C_EXG; d.eam = E_NONE; d.t = 7'd2;
                            if (ss == 2'd2 && dn) ill();
                        end
                endcase
            end else ill();
        4'hA: d.vec = 8'd10;
        4'hE:
            if (ss == 2'd3) begin
                if (!ir[11]) begin                                        // memory shift by one
                    rmw(aluop_t'({3'd0, !ir[8], ir[10:9]} + 6'(A_ASL)), SZ_W, O_ONE, 7'd5, ir[10:9] == 2'd3 ? 7'd7 :
                        ir[10:9] == 2'd0 && ir[8] ? 7'd6 : 7'd5);
                    if (!memalt) ill();
                end else begin                                            // bit fields
                    d.cls = C_BF; d.pre = P_WORD; d.eam = dn ? E_NONE : E_ADDR; d.cea = 1'b1;
                    case (ir[10:8])
                        3'd0:       d.t = dn ? 7'd6 : 7'd11;
                        3'd1, 3'd3: d.t = dn ? 7'd8 : 7'd13;
                        3'd5:       d.t = dn ? 7'd18 : 7'd24;
                        3'd7:       d.t = dn ? 7'd10 : 7'd11;
                        default:    d.t = dn ? 7'd12 : 7'd13;
                    endcase
                    if (!(dn || (ir[10:8] == 3'd0 || ir[10:8] == 3'd1 || ir[10:8] == 3'd3 || ir[10:8] == 3'd5 ?
                                 control : ctlalt))) ill();
                end
            end else begin
                d.cls = C_ALU; d.eam = E_READ; d.dst = D_E; d.size = sz; d.asel = O_COUNT;
                // The addressing field holds the operation; the operand is always Dy.
                d.op = aluop_t'({3'd0, !ir[8], ir[4:3]} + 6'(A_ASL));
                case (ir[4:3])
                    2'd0:    d.t = ir[8] ? 7'd8 : 7'd6;
                    2'd1:    d.t = ir[5] ? 7'd6 : 7'd4;
                    2'd2:    d.t = 7'd12;
                    default: d.t = 7'd8;
                endcase
            end
        default: begin                                                    // line F
            d.vec = 8'd11;
            d.priv = ir[11:9] != 3'd0 && (ir[8:6] == 3'd4 && (ctlalt || mode == 3'd4) ||
                                          ir[8:6] == 3'd5 && (control || mode == 3'd3));
            if (M68030 && ir[11:6] == 6'd0) begin                         // PMOVE, PTEST, PFLUSH, PLOAD
                d.cls = C_MMU; d.pre = P_WORD; d.cea = 1'b1; d.eam = ctlalt ? E_ADDR : E_NONE; d.size = SZ_L;
                d.priv = 1'b1; d.t = 7'd5;
            end else if (COPROCESSOR && (!M68030 || ir[11:9] != 3'd0) &&        // the 68030's own MMU is number 0
                         (ir[8:6] == 3'd0 || ir[8:6] == 3'd2 || ir[8:6] == 3'd3 ||
                          (ir[8:6] == 3'd1 && (dalt || an || (m7 && ry >= 3'd2 && ry <= 3'd4))) ||
                          (ir[8:6] == 3'd4 && (ctlalt || mode == 3'd4)) || (ir[8:6] == 3'd5 && (control || mode == 3'd3)))) begin
                d.cls = C_CP; d.pre = ir[8:7] == 2'd0 ? P_WORD : P_NONE; d.cea = 1'b1; d.eam = E_ADDR; d.t = 7'd2;
                d.priv = ir[8];
            end
        end
        endcase
    end
endmodule

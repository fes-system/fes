// SPDX-License-Identifier: GPL-3.0-or-later
// One step of a common instruction: the first word, three more, and which step this is.
// The instruction is known to be legal and not one of the sequencer's. If its address is too complex, the
// sequencer works it out first and comes back with eat set, and then (A7) in the instruction stands for EAT.
module fast68k_decode import fast68k_pkg::*; (
    input  logic [15:0] w, input logic [15:0] x [3],
    input  logic [31:0] pc, fall,
    input  logic [1:0]  step,
    input  logic        eat,
    input  logic [31:0] next,             // the last step's displacement and 4
    output uop_t        u,
    output logic        more,             // another step follows
    output logic [31:0] target, output logic direct
);
    logic [5:0] ea; logic [1:0] sz; logic [2:0] dn; logic [31:0] imm32; logic first;
    assign ea = w[5:0]; assign dn = w[11:9]; assign first = step == 2'd0;
    assign imm32 = {x[0], x[1]};
    // Effective address from the words at o.
    task automatic address(input logic [5:0] m, input logic [1:0] o);
        logic [15:0] p, q, r;
        p = o == 2'd0 ? x[0] : o == 2'd1 ? x[1] : x[2];
        q = o == 2'd0 ? x[1] : x[2];
        r = x[2];
        u.base = m[2:0]; u.ua = m[2:0]; u.inc = (u.sz == 2'd0 && m[2:0] != 3'd7) ? 3'd1 : u.sz == 2'd2 ? 3'd4 : 3'd2;
        case (m[5:3])
            3'd2: begin u.bv = 1'b1; u.bt = eat; end
            3'd3: begin u.bv = 1'b1; u.upd = 1'b1; u.post = 1'b1; end
            3'd4: begin u.bv = 1'b1; u.upd = 1'b1; u.disp = -32'(u.inc); end
            3'd5: begin u.bv = 1'b1; u.disp = 32'(signed'(p)); end
            default:
                if (m[5:3] == 3'd6 || m[2:0] == 3'd3) begin
                    u.bv = m[5:3] == 3'd6; u.pcrel = m[5:3] == 3'd7;
                    u.xv = 1'b1; u.idx = p[15:12]; u.xw = !p[11]; u.scale = p[10:9]; u.disp = 32'(signed'(p[7:0]));
                    if (p[8]) begin
                        if (p[7]) begin u.bv = 1'b0; u.pcrel = 1'b0; end
                        if (p[6]) u.xv = 1'b0;
                        u.disp = p[5:4] == 2'd1 ? 32'd0 : p[5:4] == 2'd2 ? 32'(signed'(q)) : {q, r};
                    end
                    if (u.pcrel) u.disp = u.disp + pc + 32'd2 + {29'd0, o, 1'b0};
                end else case (m[2:0])
                    3'd0: u.disp = 32'(signed'(p));
                    3'd1: u.disp = {p, q};
                    default: u.disp = 32'(signed'(p)) + pc + 32'd2 + {29'd0, o, 1'b0};
                endcase
        endcase
    endtask
    // An operand that is read: from a register, the instruction or memory.
    task automatic source(input logic [5:0] m, input logic [1:0] o);
        if (m[5:4] == 2'd0) begin u.a = S_REG; u.ra = {1'b0, m[3:0]}; end
        else if (m == 6'o74) begin
            u.a = S_IMM; u.imm = u.sz == 2'd2 ? (o == 2'd0 ? imm32 : {x[1], x[2]}) : 32'(signed'(o == 2'd0 ? x[0] : x[1]));
        end else begin u.a = S_MEM; u.ld = 1'b1; address(m, o); end
    endtask
    // A data-alterable destination that is read and written.
    task automatic modify(input logic [5:0] m, input logic [1:0] o, input logic keep);
        if (m[5:4] == 2'd0) begin u.b = S_REG; u.rb = {1'b0, m[3:0]}; u.wr = !keep; u.rd = {1'b0, m[3:0]}; end
        else begin u.b = S_MEM; u.ld = 1'b1; u.st = !keep; address(m, o); end
    endtask
    task automatic early(input logic [2:0] a);                       // the address adder's result goes into An
        u.upd = 1'b1; u.post = 1'b0; u.ua = a; u.ld = 1'b0; u.st = 1'b0; u.wr = 1'b0; u.fl = 1'b0;
    endtask
    task automatic to_tmp(output logic again); u.wr = 1'b1; u.rd = TMP; u.wl = 1'b1; u.fl = 1'b0; u.flx = 1'b0; again = 1'b1; endtask
    task automatic push(); address(6'o47, 2'd0); u.st = 1'b1; endtask
    logic [1:0] sw;
    always_comb begin
        u = '0; more = 1'b0; direct = 1'b0; target = pc + 32'd2 + 32'(signed'(w[7:0]));
        sz = w[7:6]; u.sz = sz; u.fl = 1'b1; sw = ea_words(ea, w[13:12] == 2'd2);
        case (w[15:12])
            4'h0:
                if (w[8] || w[11:8] == 4'h8) begin                     // bit operations
                    u.sz = ea[5:3] == 0 ? 2'd2 : 2'd0; u.op = alu_t'(6'(A_BTST) + 6'(w[7:6]));
                    if (w[8]) begin u.a = S_REG; u.ra = {2'b00, dn}; end else begin u.a = S_IMM; u.imm = 32'(x[0]); end
                    if (ea == 6'o74) begin u.b = S_IMM; u.imm = 32'(x[0]); end                                   // BTST Dn,#
                    else modify(ea, {1'b0, !w[8]}, w[7:6] == 0);
                end else begin
                    case (w[11:9]) 3'd0: u.op = A_OR; 3'd1: u.op = A_AND; 3'd2: u.op = A_SUB; 3'd3: u.op = A_ADD; 3'd5: u.op = A_EOR; default: u.op = A_CMP; endcase
                    u.flx = w[11:9] == 3'd2 || w[11:9] == 3'd3;
                    u.a = S_IMM; u.imm = sz == 2'd2 ? imm32 : 32'(signed'(x[0]));
                    if (sz == 2'd2 && ea[5:3] >= 3'd5 && ea_words(ea, 1'b0) == 2'd2 && first) begin u.op = A_MOVE; to_tmp(more); end
                    else begin
                        if (!first) begin u.a = S_REG; u.ra = TMP; end
                        modify(ea, !first ? 2'd0 : sz == 2'd2 ? 2'd2 : 2'd1, w[11:9] == 3'd6);
                    end
                end
            4'h1, 4'h2, 4'h3: begin
                u.sz = w[13:12] == 2'd1 ? 2'd0 : w[13:12] == 2'd3 ? 2'd1 : 2'd2; u.op = A_MOVE;
                if (w[8:6] <= 3'd1) begin
                    source(ea, 2'd0); u.wr = 1'b1; u.rd = {1'b0, w[6], dn}; u.b = S_REG; u.rb = u.rd;
                    if (w[6]) begin
                        u.fl = 1'b0; u.asx = 1'b1; u.wl = 1'b1;
                        if (ea == 6'o74) begin u.disp = u.imm; early(dn); end                               // MOVEA #
                        else if (ea[5:4] == 0) begin                                                          // MOVEA Rn
                            u.xv = 1'b1; u.idx = ea[3:0]; u.xw = u.sz == 2'd1; early(dn);
                        end
                    end
                end else if (first && (ea[5:4] != 0 && ea != 6'o74 || 3'(sw) + 3'(ea_words({w[8:6], dn}, 1'b0)) > 3'd3)) begin
                    source(ea, 2'd0); to_tmp(more);
                end else begin
                    if (!first) begin u.a = S_REG; u.ra = TMP; address({w[8:6], dn}, 2'd0); end
                    else begin source(ea, 2'd0); address({w[8:6], dn}, sw); end
                    u.st = 1'b1;
                end
            end
            4'h4:
                // verilator lint_off CASEOVERLAP
                casez (w[11:0])                                        // the first that fits
                    12'b1001_1100_0???: begin u.sz = 2'd2; u.op = A_EXTBL; u.a = S_REG; u.ra = {2'b00, ea[2:0]}; u.wr = 1'b1; u.rd = u.ra; u.wl = 1'b1; end
                    12'b???1_11??_????: begin                          // LEA; EXTB, above, is one that has no address
                        u.sz = 2'd2; address(ea, 2'd0); early(dn);
                    end
                    12'b???1_????_????: begin                          // CHK
                        u.sz = w[7] ? 2'd1 : 2'd2; u.op = A_CHK; source(ea, 2'd0); u.b = S_REG; u.rb = {2'b00, dn}; u.tr = T_UNIT;
                    end
                    12'b0000_????_????: begin u.op = A_NEGX; u.flx = 1'b1; modify(ea, 2'd0, 1'b0); end
                    12'b0010_????_????: begin u.op = A_MOVE; u.a = S_IMM; modify(ea, 2'd0, 1'b0); u.ld = 1'b0; end                       // CLR
                    12'b0100_????_????: begin u.op = A_NEG; u.flx = 1'b1; modify(ea, 2'd0, 1'b0); end
                    12'b0110_????_????: begin u.op = A_NOT; modify(ea, 2'd0, 1'b0); end
                    12'b1010_11??_????: begin u.sz = 2'd0; u.op = A_TAS; modify(ea, 2'd0, 1'b0); end
                    12'b1010_????_????: begin u.op = A_MOVE; source(ea, 2'd0); end                                                     // TST
                    12'b1000_00??_????: begin u.op = A_NBCD; u.flx = 1'b1; modify(ea, 2'd0, 1'b0); end
                    12'b1000_0100_0???: begin u.op = A_SWAP; u.sz = 2'd2; u.a = S_REG; u.ra = {2'b00, ea[2:0]}; u.wr = 1'b1; u.rd = u.ra; u.wl = 1'b1; end
                    12'b1000_1???_????: begin u.op = w[6] ? A_EXTL : A_EXTW; u.sz = w[6] ? 2'd2 : 2'd1; u.a = S_REG; u.ra = {2'b00, ea[2:0]}; u.b = S_REG; u.rb = u.ra; u.wr = 1'b1; u.rd = u.ra; end
                    12'b1000_01??_????: begin                          // PEA
                        u.sz = 2'd2; u.op = A_MOVE;
                        if (first) begin address(ea, 2'd0); u.a = S_AG; to_tmp(more); end
                        else begin u.fl = 1'b0; u.a = S_REG; u.ra = TMP; push(); end
                    end
                    12'b1100_0???_????: begin                          // MULx.L: the low half, then the high. DIVx.L: the dividend's high half, the quotient, the remainder
                        u.sz = 2'd2; u.b = S_REG; u.wr = 1'b1; u.wl = 1'b1;
                        if (w[6] && x[0][10] && first) begin u.op = A_LATCH; u.a = S_REG; u.ra = {2'b00, x[0][2:0]}; u.wr = 1'b0; u.fl = 1'b0; more = 1'b1; end
                        else if (step == {w[6] && x[0][10], !(w[6] && x[0][10])}) begin
                            u.op = w[6] ? A_REM : A_MULHI; u.rb = {2'b00, x[0][2:0]}; u.rd = u.rb; u.fl = 1'b0;
                        end else begin
                            u.op = w[6] ? (x[0][10] ? (x[0][11] ? A_DIVSQ : A_DIVUQ) : x[0][11] ? A_DIVSL : A_DIVUL) :
                                          (x[0][10] ? (x[0][11] ? A_MULQS : A_MULQ) : x[0][11] ? A_MULLS : A_MULL);
                            source(ea, 2'd1); u.rb = {2'b00, x[0][14:12]}; u.rd = u.rb; if (w[6]) u.tr = T_UNIT;
                            more = w[6] ? x[0][2:0] != x[0][14:12] : x[0][10];
                        end
                    end
                    12'b1110_0101_0???: begin                          // LINK.W
                        u.sz = 2'd2; u.fl = 1'b0; u.op = A_MOVE; u.bv = 1'b1; u.base = 3'd7;
                        case (step)
                            2'd0: begin more = 1'b1; u.a = ea[2:0] == 3'd7 ? S_AG : S_REG; u.ra = {2'b01, ea[2:0]}; push(); end
                            2'd1: begin more = 1'b1; early(ea[2:0]); end
                            default: begin u.disp = 32'(signed'(x[0])); early(3'd7); end
                        endcase
                    end
                    12'b1110_0101_1???: begin                          // UNLK: A7 from An, An from the stack
                        u.sz = 2'd2; u.fl = 1'b0; address({3'd3, ea[2:0]}, 2'd0); u.ua = 3'd7; u.ld = 1'b1; u.a = S_MEM; u.wr = 1'b1; u.rd = {2'b01, ea[2:0]}; u.wl = 1'b1;
                    end
                    12'b1110_0111_0100: begin                          // RTD
                        u.sz = 2'd2;
                        if (first) begin address(6'o37, 2'd0); u.ld = 1'b1; u.a = S_MEM; to_tmp(more); end
                        else begin u.bv = 1'b1; u.base = 3'd7; u.disp = 32'(signed'(x[0])); early(3'd7); u.a = S_REG; u.ra = TMP; u.br = B_IND; u.ret = 1'b1; end
                    end
                    12'b1110_0111_0101: begin u.sz = 2'd2; u.fl = 1'b0; address(6'o37, 2'd0); u.ld = 1'b1; u.a = S_MEM; u.br = B_IND; u.ret = 1'b1; end
                    12'b1110_1???_????: begin                          // JSR, JMP
                        u.sz = 2'd2; u.fl = 1'b0; u.op = A_MOVE;
                        direct = ea == 6'o70 || ea == 6'o71 || ea == 6'o72;
                        address(ea, 2'd0); target = u.disp;
                        if (direct) begin
                            u.br = B_ALWAYS; u.disp = '0;
                            if (!w[6]) begin u.call = 1'b1; u.a = S_IMM; u.imm = fall; push(); end
                        end else if (w[6]) begin u.br = B_IND; u.a = S_AG; end
                        else if (first) begin u.a = S_AG; to_tmp(more); end
                        else begin                                      // the target from TMP, the return address to the stack
                            u.bv = 1'b0; u.bt = 1'b0; u.pcrel = 1'b0; u.xv = 1'b0; u.br = B_IND; u.call = 1'b1; u.imm = fall; u.a = S_REG; u.ra = TMP; push();
                        end
                    end
                    default: u.fl = 1'b0;                              // NOP
                endcase
            4'h5:
                if (sz == 2'd3) begin
                    u.fl = 1'b0; u.cc = w[11:8];
                    if (ea[5:3] == 3'd1) begin                         // DBcc
                        u.sz = 2'd1; u.op = A_DBCC; u.b = S_REG; u.rb = {2'b00, ea[2:0]}; u.wr = 1'b1; u.rd = u.rb; u.br = B_DBCC;
                        target = pc + 32'd2 + 32'(signed'(x[0]));
                    end else begin u.sz = 2'd0; u.op = A_SCC; modify(ea, 2'd0, 1'b0); u.ld = 1'b0; end
                end else begin
                    u.op = w[8] ? A_SUB : A_ADD; u.flx = 1'b1; u.a = S_IMM; u.imm = {28'd0, dn == 0, dn};
                    if (ea[5:3] == 3'd1) begin
                        u.flx = 1'b0; u.bv = 1'b1; u.base = ea[2:0]; u.disp = w[8] ? -u.imm : u.imm; early(ea[2:0]);
                    end else modify(ea, 2'd0, 1'b0);
                end
            4'h6: begin
                u.fl = 1'b0; u.cc = w[11:8]; u.br = w[11:8] <= 4'd1 ? B_ALWAYS : B_COND; direct = w[11:8] <= 4'd1;
                if (w[7:0] == 8'h00) target = pc + 32'd2 + 32'(signed'(x[0]));
                if (w[7:0] == 8'hFF) target = pc + 32'd2 + imm32;
                if (w[11:8] == 4'd1) begin u.sz = 2'd2; u.op = A_MOVE; u.call = 1'b1; u.a = S_IMM; u.imm = fall; push(); end
            end
            4'h7: begin u.sz = 2'd2; u.op = A_MOVE; u.a = S_IMM; u.imm = 32'(signed'(w[7:0])); u.wr = 1'b1; u.rd = {2'b00, dn}; u.wl = 1'b1; end
            4'h8, 4'h9, 4'hB, 4'hC, 4'hD: begin
                case (w[15:12]) 4'h8: u.op = A_OR; 4'h9: u.op = A_SUB; 4'hC: u.op = A_AND; 4'hD: u.op = A_ADD; default: u.op = w[8] ? A_EOR : A_CMP; endcase
                u.flx = w[15:12] == 4'h9 || w[15:12] == 4'hD;
                if (sz == 2'd3) begin
                    u.sz = w[8] ? 2'd2 : 2'd1; u.flx = 1'b0;
                    if (w[13:12] == 2'd0) begin                        // MULx.W, DIVx.W
                        u.sz = 2'd1; u.op = w[14] ? (w[8] ? A_MULS : A_MULU) : w[8] ? A_DIVSW : A_DIVUW; if (!w[14]) u.tr = T_UNIT;
                        source(ea, 2'd0); u.b = S_REG; u.rb = {2'b00, dn}; u.wr = 1'b1; u.rd = u.rb; u.wl = 1'b1;
                    end else begin                                     // ADDA, SUBA, CMPA
                        source(ea, 2'd0); u.asx = 1'b1; u.b = S_REG; u.rb = {2'b01, dn}; u.rd = u.rb; u.wl = 1'b1;
                        if (w[15:12] == 4'hB) u.op = A_CMP;
                        else begin
                            u.fl = 1'b0; u.wr = 1'b1;
                            if (ea == 6'o74) begin u.bv = 1'b1; u.base = dn; u.disp = w[15:12] == 4'h9 ? -u.imm : u.imm; early(dn); end
                            else if (ea[5:4] == 0 && w[15:12] == 4'hD) begin
                                u.bv = 1'b1; u.base = dn; u.xv = 1'b1; u.idx = ea[3:0]; u.xw = !w[8]; early(dn);
                            end
                        end
                    end
                end else if (w[8] && ea[5:4] == 0 && !(w[15:12] == 4'hB && ea[5:3] == 0)) begin
                    if (w[15:12] == 4'hC && sz != 0) begin             // EXG
                        u.sz = 2'd2; u.fl = 1'b0; u.op = A_MOVE; u.a = S_REG; u.wr = 1'b1; u.wl = 1'b1;
                        case (step)
                            2'd0: begin u.ra = {1'b0, !w[7] && ea[3], dn}; to_tmp(more); end
                            2'd1: begin u.ra = {1'b0, ea[3], ea[2:0]}; u.rd = {1'b0, !w[7] && ea[3], dn}; more = 1'b1; end
                            default: begin u.ra = TMP; u.rd = {1'b0, ea[3], ea[2:0]}; end
                        endcase
                    end else begin                                     // ADDX, SUBX, ABCD, SBCD, CMPM
                        case (w[15:12]) 4'h8: u.op = A_SBCD; 4'hC: u.op = A_ABCD; 4'h9: u.op = A_SUBX; 4'hD: u.op = A_ADDX; default: u.op = A_CMP; endcase
                        u.flx = w[15:12] != 4'hB;
                        if (ea[3] && first) begin u.op = A_MOVE; source({w[15:12] == 4'hB ? 3'd3 : 3'd4, ea[2:0]}, 2'd0); to_tmp(more); end
                        else begin
                            u.a = S_REG; u.ra = ea[3] ? TMP : {2'b00, ea[2:0]};
                            modify({ea[3] ? (w[15:12] == 4'hB ? 3'd3 : 3'd4) : 3'd0, dn}, 2'd0, w[15:12] == 4'hB);
                        end
                    end
                end
                else if (w[8]) begin u.a = S_REG; u.ra = {2'b00, dn}; modify(ea, 2'd0, 1'b0); end
                else begin source(ea, 2'd0); u.b = S_REG; u.rb = {2'b00, dn}; u.wr = u.op != A_CMP; u.rd = u.rb; end
            end
            4'hE: begin
                u.flx = 1'b1;
                case ({sz == 2'd3 ? w[10:9] : w[4:3], w[8]})
                    3'b000: u.op = A_ASR; 3'b001: u.op = A_ASL; 3'b010: u.op = A_LSR; 3'b011: u.op = A_LSL; 3'b100: u.op = A_ROXR; 3'b101: u.op = A_ROXL;
                    3'b110: begin u.op = A_ROR; u.flx = 1'b0; end default: begin u.op = A_ROL; u.flx = 1'b0; end
                endcase
                u.a = S_IMM; u.imm = {28'd0, dn == 0, dn};
                if (sz == 2'd3) begin u.sz = 2'd1; u.imm = 32'd1; modify(ea, 2'd0, 1'b0); end
                else begin
                    u.b = S_REG; u.rb = {2'b00, ea[2:0]}; u.wr = 1'b1; u.rd = u.rb;
                    if (w[5]) begin u.a = S_REG; u.ra = {2'b00, dn}; end
                end
            end
            4'hF: begin                                                // FPU
                u.fl = 1'b0; u.fx = first; u.op = A_MOVE;
                if (w[7]) begin                                        // FBcc
                    u.op = A_FPU; u.imm = {12'd0, 4'd12, 11'd0, w[4:0]}; u.sz = 2'd2; u.fk = FK_COMMIT; u.tr = T_UNIT; u.br = B_COND; u.fc = 1'b1;
                    target = pc + 32'd2 + (w[6] ? imm32 : 32'(signed'(x[0])));
                end else if (!x[0][14]) begin u.imm = {16'd0, x[0]}; u.sz = 2'd2; u.fk = FK_GO; end
                else begin
                    u.sz = x[0][12:10] == 3'd4 ? 2'd1 : x[0][12:10] == 3'd6 ? 2'd0 : 2'd2; more = x[0][12:10] == 3'd2 ? step != 2'd2 : x[0][12:10] == 3'd5 && first;
                    if (!x[0][13]) begin
                        source(ea, 2'd1); u.wl = 1'b1; u.fk = more ? FK_DATA : FK_GO;
                    end else begin
                        u.op = A_FPU; if (!more) u.fk = FK_COMMIT;
                        if (ea[5:3] == 3'd0) begin u.wr = 1'b1; u.b = S_REG; u.rb = {2'b00, ea[2:0]}; u.rd = u.rb; end else begin address(ea, 2'd1); u.st = 1'b1; end
                    end
                    u.imm = {14'd0, x[0][13] ? step : 2'd0, x[0]};
                    // An moves with every long word of -(An)+; -(An) goes all the way at first.
                    if (ea[5:3] == 3'd4 && x[0][12:10] inside {3'd2, 3'd5}) begin
                        u.upd = first; u.disp = !first ? {28'd0, step, 2'b00} : x[0][10] ? -32'd8 : -32'd12;
                    end else if (!first && ea[5:3] != 3'd3) begin
                        u.disp = next; if (ea[5:3] == 3'd2) u.disp = {28'd0, step, 2'b00};
                    end
                end
            end
            default: ;
        endcase
        // SUBA.W and CMPA.W with a register: sign-extend it first.
        if (!u.upd && u.asx && u.wl && u.a == S_REG && u.sz == 2'd1) begin
            if (first) begin u.op = A_EXTL; u.sz = 2'd2; u.b = S_REG; u.asx = 1'b0; to_tmp(more); end
            else u.ra = TMP;
        end
    end
endmodule

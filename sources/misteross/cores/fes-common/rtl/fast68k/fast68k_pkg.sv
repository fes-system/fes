// SPDX-License-Identifier: GPL-3.0-or-later
// Types of the fast 680x0: micro-operations, and what an opcode is before anything else is known about it.
package fast68k_pkg;
    // A number in the FPU has class bits, a biased exponent of 18 bits and 64 bits of significand with the top bit set, also for
    // what is denormal in memory.
    typedef struct packed {logic s, z, i, n; logic signed [17:0] e; logic [63:0] m;} fnum_t;      // zero, infinity, NaN
    typedef enum logic [2:0] {P_ADD, P_MUL, P_PASS, P_DIV, P_SQRT, P_INT, P_CMP} fop_t;            // b is the source; ADD and CMP: a + b
    // The first 32 are done by the ALU in one clock. The others go to the unit beside it (fast68k_slow).
    typedef enum logic [5:0] {A_MOVE, A_ADD, A_SUB, A_CMP, A_AND, A_OR, A_EOR, A_NOT, A_NEG, A_EXTW, A_EXTL, A_EXTBL, A_SWAP,
        A_ASL, A_LSL, A_LSR, A_ASR, A_ROL, A_ROR, A_BTST, A_BCHG, A_BCLR, A_BSET, A_SCC, A_DBCC,
        A_MULU = 6'd32, A_MULS, A_MULL, A_MULLS, A_MULQ, A_MULQS, A_MULHI,     // Q: the 64-bit product; MULHI: its upper half
        A_DIVUW, A_DIVSW, A_DIVUL, A_DIVSL, A_DIVUQ, A_DIVSQ, A_REM,           // Q: the latch has the dividend's upper half
        A_LATCH, A_ADDX, A_SUBX, A_NEGX, A_ABCD, A_SBCD, A_NBCD, A_ROXL, A_ROXR, A_TAS, A_PACK, A_UNPK, A_CHK, A_CMP2, A_BF, A_BFLO, A_FPU} alu_t;          // FPU: a number, condition or register from there
    typedef enum logic [1:0] {S_REG, S_IMM, S_MEM, S_AG} src_t;      // S_AG: the address adder's result
    typedef enum logic [2:0] {B_NONE, B_COND, B_ALWAYS, B_IND, B_DBCC} br_t;
    typedef enum logic [2:0] {T_NONE, T_UNIT, T_COND, T_FETCH, T_AGAIN, T_FP} trap_t;     // the slow unit says so; the condition; always; an FPU exception that waited
    // For the FPU, in W: a long word of an operand; the last one and the command; the same for FMOVEM; a control register; the result
    // of an earlier step counts now; an instruction for software; a long word of a state frame.
    typedef enum logic [2:0] {FK_NONE, FK_DATA, FK_GO, FK_RAW, FK_CTL, FK_COMMIT, FK_CAP, FK_FRAME} fk_t;
    // Registers 16 to 23 are the micro-operations' own.
    localparam logic [4:0] TMP = 5'd16, T1 = 5'd17, T2 = 5'd18, T3 = 5'd19, T4 = 5'd20, T5 = 5'd21, EAT = 5'd22;
    typedef struct packed {
        logic        bv, bt; logic [2:0] base; logic pcrel;          // address: An, or EAT, or PC, or nothing
        logic        xv; logic [3:0] idx; logic xw; logic [1:0] scale;
        logic [31:0] disp;
        logic        upd, post; logic [2:0] ua;                      // An changes in AG; post: by adding inc after use
        logic [2:0]  inc;
        logic        ld, st, probe;                                  // probe: only asks whether the access is allowed
        logic        ovr, ovs;                                       // MOVES: supervisor space or not
        logic [1:0]  sz;                                             // 0 byte, 1 word, 2 long
        alu_t        op;
        src_t        a; logic [4:0] ra; logic asx;                   // asx: word operand is sign-extended to a long
        src_t        b; logic [4:0] rb;
        logic        wr; logic [4:0] rd; logic wl;                   // wl: writes all 32 bits
        logic        fl, flx;                                        // sets N Z V C; X
        logic [31:0] imm;
        br_t         br; logic [3:0] cc;
        logic        call, ret, dumb;                                // dumb: the branch cache does not learn it
        trap_t       tr;
        fk_t         fk; logic fc, fx;                               // fc: the condition is the FPU's; fx: takes its waiting exception
    } uop_t;
    typedef enum logic [3:0] {X_NONE, X_DATA, X_FETCH, X_DIV0, X_CHK, X_TRAPV, X_ODD, X_AGAIN, X_FP} exc_t;

    // Where an access goes: its bytes lie in one or two long words. Rows of the cache for the one at an address that
    // is 0 modulo 8 (e) and the one at 4 (o); the pages of the first byte and of four bytes further.
    typedef struct packed {logic [31:0] addr; logic [31:12] page4; logic [11:3] ei, oi; logic [7:0] be; logic s; logic [1:0] sz;} loc_t;
    // Control registers that the memory unit looks at.
    typedef struct packed {logic e, p; logic [31:9] urp, srp; logic [31:0] itt0, itt1, dtt0, dtt1; logic dc;} mmu_t;

    // What the memory unit does for privileged instructions.
    typedef enum logic [2:0] {C_FLUSHV, C_PTESTR, C_PTESTW, C_PUSH, C_INV} cmd_t;

    typedef enum logic [4:0] {K_ILL, K_FAST, K_MOVE, K_MOVEP, K_CHK2, K_CAS, K_CAS2, K_MOVES, K_IMMSR, K_FROMSR, K_TOSR, K_LINKL, K_BKPT,
        K_MOVEM, K_TRAP, K_USP, K_RESET, K_STOP, K_RTE, K_TRAPCC, K_RTR, K_MOVEC, K_PACK, K_BF, K_LINEA, K_LINEF, K_MMU, K_CACHE, K_MOVE16, K_EXC, K_START, K_FP} kind_t;
    // K_FAST and K_MOVE go through the decoder; if their address is too complex for it, and for all the others, the sequencer.
    // The arithmetic instructions that a 68040 has in hardware.
    function automatic logic hw(input logic [6:0] o);
        hw = o inside {7'h00, 7'h04, 7'h18, 7'h1A, 7'h20, 7'h22, 7'h23, 7'h24, 7'h27, 7'h28, 7'h38, 7'h3A, 7'h40, 7'h41, 7'h44, 7'h45, 7'h58, 7'h5A, 7'h5C, 7'h5E,
                       7'h60, 7'h62, 7'h63, 7'h64, 7'h66, 7'h67, 7'h68, 7'h6C};
    endfunction
    // Those that a 68882 has besides, which software does on a 68040.
    function automatic logic by_software(input logic [6:0] o);
        by_software = o inside {7'h01, 7'h02, 7'h03, 7'h06, 7'h08, 7'h09, 7'h0A, 7'h0C, 7'h0D, 7'h0E, 7'h0F, 7'h10, 7'h11, 7'h12, 7'h14, 7'h15, 7'h16, 7'h19,
                         7'h1C, 7'h1D, 7'h1E, 7'h1F, 7'h21, 7'h25, 7'h26, [7'h30:7'h37]};
    endfunction
    // The FPU instructions that the decoder does, from their second word c and the address in the first.
    function automatic logic fp_easy(input logic [15:0] c, input logic [5:0] ea);
        logic fits; fits = c[12:10] != 3'd3 && c[12:10] != 3'd7 && (ea[5:3] != 3'd0 || !(c[12:10] inside {3'd2, 3'd5}));
        case (c[15:13])
            3'd0: fp_easy = ea == 6'd0 && hw(c[6:0]);
            3'd2: fp_easy = fits && hw(c[6:0]);
            3'd3: fp_easy = fits && !(ea[5:3] == 3'd7 && ea[2:1] != 2'd0);
            default: fp_easy = 1'b0;
        endcase
    endfunction
    function automatic kind_t kind(input logic [15:0] w);
        logic dn, an, m7, any, data, memalt, dalt, control, ctlalt, imm; logic [1:0] ss; logic [2:0] m, r;
        m = w[5:3]; r = w[2:0]; ss = w[7:6];
        dn = m == 0; an = m == 1; m7 = m == 7; imm = m7 && r == 4; any = !m7 || r <= 4; data = any && !an;
        memalt = (m >= 2 && !m7) || (m7 && r <= 1); dalt = dn || memalt;
        control = m == 2 || m == 5 || m == 6 || (m7 && r <= 3); ctlalt = control && !(m7 && r >= 2);
        kind = K_FAST;
        case (w[15:12])
            4'h0:
                if (w[8] && an) kind = K_MOVEP;
                else if (w[8] || w[11:8] == 4'h8) begin if (!(ss == 0 ? data && (w[8] || !imm) : dalt)) kind = K_ILL; end
                else if (ss == 2'd3) begin
                    if (!w[11]) kind = w[10:9] != 2'd3 && control ? K_CHK2 : K_ILL;
                    else if (w[10:9] == 0) kind = K_ILL;
                    else kind = w[5:0] == 6'h3C && w[10] ? K_CAS2 : memalt ? K_CAS : K_ILL;
                end else if (w[11:8] == 4'hE) kind = memalt ? K_MOVES : K_ILL;
                else if (w[11:9] == 3'd6) begin if (!data || imm) kind = K_ILL; end
                else if (imm && !ss[1] && (w[11:9] == 0 || w[11:9] == 1 || w[11:9] == 5)) kind = K_IMMSR;
                else if (!dalt || w[11:9] == 3'd7) kind = K_ILL;
            4'h1, 4'h2, 4'h3:
                kind = !any || (w[13:12] == 2'd1 && (an || w[8:6] == 3'd1)) || (w[8:6] == 3'd7 && w[11:9] > 3'd1) ? K_ILL : K_MOVE;
            4'h4:
                if (w[8]) begin
                    if (ss == 2'd3) begin if (!(control || (w[11:9] == 3'd4 && dn))) kind = K_ILL; end
                    else if (ss == 2'd1 || !data) kind = K_ILL;
                end else casez (w[11:6])
                    6'b000_0??, 6'b001_0??: kind = !dalt ? K_ILL : ss == 2'd3 ? K_FROMSR : K_FAST;
                    6'b010_0??, 6'b011_0??: kind = ss == 2'd3 ? (data ? K_TOSR : K_ILL) : dalt ? K_FAST : K_ILL;
                    6'b100_000: kind = an ? K_LINKL : dalt ? K_FAST : K_ILL;
                    6'b100_001: kind = an ? K_BKPT : dn || control ? K_FAST : K_ILL;
                    6'b100_01?: kind = dn ? K_FAST : ctlalt || m == 3'd4 ? K_MOVEM : K_ILL;
                    6'b110_01?: kind = control || m == 3'd3 ? K_MOVEM : K_ILL;
                    6'b101_0??: if (ss == 2'd3 ? !dalt : !any || (an && ss == 0)) kind = K_ILL;
                    6'b110_00?: if (!data) kind = K_ILL;
                    6'b111_001:
                        case (m)
                            3'd0, 3'd1: kind = K_TRAP;
                            3'd2, 3'd3: kind = K_FAST;
                            3'd4, 3'd5: kind = K_USP;
                            3'd6: case (r)
                                3'd0: kind = K_RESET; 3'd2: kind = K_STOP; 3'd3: kind = K_RTE; 3'd6: kind = K_TRAPCC; 3'd7: kind = K_RTR; default: kind = K_FAST;
                            endcase
                            default: kind = r == 3'd2 || r == 3'd3 ? K_MOVEC : K_ILL;
                        endcase
                    6'b111_01?: if (!control) kind = K_ILL;
                    default: kind = K_ILL;
                endcase
            4'h5:
                if (ss == 2'd3) begin if (m7 && r >= 2 && r <= 4) kind = K_TRAPCC; else if (!an && !dalt) kind = K_ILL; end
                else if (!(dalt || an) || (an && ss == 0)) kind = K_ILL;
            4'h6: ;
            4'h7: if (w[8]) kind = K_ILL;
            4'h8, 4'h9, 4'hB, 4'hC, 4'hD:
                if (ss == 2'd3) begin if (!(w[13:12] == 2'd0 ? data : any)) kind = K_ILL; end
                else if (!w[8]) begin if (!any || (an && (ss == 0 || w[13:12] == 2'd0))) kind = K_ILL; end
                else if (w[15:12] == 4'hB) begin if (!an && !dalt) kind = K_ILL; end
                else if (dn || an) begin
                    if (w[15:12] == 4'h8 && ss != 0) kind = K_PACK;
                    if (w[15:12] == 4'hC && ss == 2'd2 && dn) kind = K_ILL;
                end else if (!memalt) kind = K_ILL;
            4'hA: kind = K_LINEA;
            4'hE: if (ss == 2'd3) begin
                    if (!w[11]) begin if (!memalt) kind = K_ILL; end
                    else kind = dn || (w[10:8] == 0 || w[10:8] == 1 || w[10:8] == 3 || w[10:8] == 5 ? control : ctlalt) ? K_BF : K_ILL;
                end
            4'hF: kind = w[11:8] == 4'h4 && w[4:3] != 0 ? K_CACHE : w[11:5] == 7'b0101_000 || w[11:3] == 9'b0101_01001 || w[11:3] == 9'b0101_01101 ? K_MMU :
                    w[11:6] == 6'b0110_00 && w[5:3] <= 3'd4 ? K_MOVE16 :
                    w[11:9] == 3'd1 && (w[8:6] == 3'd0 ? any : w[8:6] == 3'd1 ? dalt || an || (m7 && r >= 2 && r <= 4) : w[8:7] == 2'd1 ? !w[5] :
                        w[8:6] == 3'd4 ? ctlalt || m == 3'd4 : w[8:6] == 3'd5 && (control || m == 3'd3)) ? K_FP : K_LINEF;
            default: kind = K_ILL;
        endcase
    endfunction

    // Words that an address adds to the instruction; l: an immediate is a long word.
    function automatic logic [1:0] ea_words(input logic [5:0] ea, input logic l);
        case (ea[5:3])
            3'd5, 3'd6: ea_words = 2'd1;
            3'd7: case (ea[2:0]) 3'd1: ea_words = 2'd2; 3'd4: ea_words = l ? 2'd2 : 2'd1; 3'd0, 3'd2, 3'd3: ea_words = 2'd1; default: ea_words = 2'd0; endcase
            default: ea_words = 2'd0;
        endcase
    endfunction
    function automatic logic m_an(input logic [5:0] ea); m_an = ea[5:3] == 3'd1; endfunction
    // Kept beside each word in the instruction cache: the words in an instruction that starts here, or 0 if it is the
    // sequencer's. Bit 3: an index word follows, which may ask for more.
    function automatic logic [3:0] predecode(input logic [15:0] w);
        logic [2:0] n; logic ix; logic [5:0] ea; kind_t k;
        ea = w[5:0]; n = 3'd1; ix = ea[5:3] == 3'd6 || ea == 6'o73; k = kind(w);
        case (w[15:12])
            4'h0: if (w[8] || w[11:8] == 4'h8) n = 3'd1 + 3'(!w[8]) + 3'(ea_words(ea, 1'b0));
                  else n = 3'd2 + 3'(w[7:6] == 2'd2) + 3'(ea_words(ea, 1'b0));
            4'h1, 4'h2, 4'h3: begin
                n = 3'd1 + 3'(ea_words(ea, w[13:12] == 2'd2)) + 3'(ea_words({w[8:6], w[11:9]}, 1'b0));
                ix = ix || w[8:6] == 3'd6;
            end
            4'h4:
                if (w[11:6] == 6'b1110_01) begin n = w[5:3] == 3'd2 || w[5:0] == 6'o64 ? 3'd2 : 3'd1; ix = 1'b0; end     // LINK, RTD
                else if (w[11:7] == 5'b11000) n = 3'd2 + 3'(ea_words(ea, 1'b1));                                       // MUL.L, DIV.L
                else n = 3'd1 + 3'(ea_words(ea, w[8] ? w[7:6] == 2'd0 : w[7:6] == 2'd2));
            4'h5: if (w[7:3] == 5'b11001) n = 3'd2; else n = 3'd1 + 3'(ea_words(ea, 1'b0));
            4'h6: begin n = w[7:0] == 8'h00 ? 3'd2 : w[7:0] == 8'hFF ? 3'd3 : 3'd1; ix = 1'b0; end
            4'h7: ix = 1'b0;
            4'hE: if (w[7:6] == 2'd3) n = 3'd1 + 3'(ea_words(ea, 1'b0)); else ix = 1'b0;
            4'hF: if (w[7]) begin n = w[6] ? 3'd3 : 3'd2; ix = 1'b0; end else n = 3'd2 + 3'(ea_words(ea, 1'b0));
            default: n = 3'd1 + 3'(ea_words(ea, w[7:6] == 2'd2 || (w[8:6] == 3'd7 && w[15:12] != 4'h8 && w[15:12] != 4'hC)));
        endcase
        predecode = k == K_FAST || k == K_MOVE || (k == K_FP && (w[8:7] == 2'd1 || (w[8:6] == 3'd0 && !(m_an(ea) || ea == 6'o74)))) ? {ix, n} : 4'd0;
    endfunction
endpackage

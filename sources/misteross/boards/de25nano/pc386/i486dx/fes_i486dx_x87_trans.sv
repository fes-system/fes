// SPDX-License-Identifier: MIT
// DE25 i486DX-only fork of cores/fes-common/rtl/i386/fes_x87_trans.sv.
// Pipelines the 16x80 temporaries RAM output into its M20K hard output
// register (2-clock read latency via S_RDB2 and S_SEC2) with no_rw_check
// (no read-during-write hazard: every write state steps through S_FETCH,
// S_NORM or S_TW2 before S_DEC reads temps) and splits S_WAIT -> S_WRT so
// slow_sticky -> bk_raw -> wide_res -> t_wdata_c no longer lands in one cycle.
// The x87 transcendentals' engine, on the DE25 arithmetic backend (#1958).
//
// FSIN, FCOS, FSINCOS, FPTAN, F2XM1, FYL2X, FYL2XP1 and FPATAN are short
// sequences of the backend's own add, subtract, multiply and divide over
// constants in memory. scripts/x87_trans_ucode.py is where the sequences are
// written, where each microprogram word is defined, and where the exact
// model this engine must equal bit for bit lives; fes_x87_trans_rom and
// fes_x87_trans_pkg are generated from it. This file is the machine that
// runs them: sixteen 80-bit temporaries, an index J, an exponent E, a few
// flags and a one-level link.
//
// What the engine does not have is exception logic. `fes_i386_x87` enters it
// only for finite, non-zero operands it has already normalised, every
// intermediate operation is rounded to nearest at 64 bits and stays inside
// the normal range by construction, and the instruction's LAST operation is
// handed back unrounded, in the form the unit's A_RND takes, so that the
// final rounding under the control word, overflow, underflow and the inexact
// flag are the unit's, the same code the arithmetic uses.
//
// The backend is the unit's own `fes_x87_core`: the engine drives its
// request port while it runs, one operation at a time.
//
// FPREM, FPREM1, FRNDINT, FSCALE and FXTRACT run here too (#2027 slice 6).
// They are exact: the remainder is the trigonometric reduction's own
// bit-a-clock divider with the divisor y in place of pi/4, FRNDINT is one
// addition rounded under RC, and FSCALE and FXTRACT are exponent moves.
// FBLD runs here as well: its eighteen digits are each a table constant,
// digit times its power of ten, and summing them is exact.
module fes_i486dx_x87_trans (
    input  logic        clk,
    input  logic        reset,
    input  logic        cancel,
    // The instruction (fes_x87_trans_pkg TR_*), and its operands as the unit
    // normalises them: the sign, the unbiased exponent a denormal really
    // has, and the significand with bit 63 set. y is ST(1) of a two-operand
    // form.
    input  logic        start,
    input  logic [3:0]  instruction,
    input  logic [1:0]  rc,          // the control word's RC, for ADDRC
    input  logic        xs,
    input  logic signed [17:0] xe,
    input  logic [63:0] xm,
    input  logic        ys,
    input  logic signed [17:0] ye,
    input  logic [63:0] ym,
    // FBLD's operand's digits, its low 72 bits, least significant first.
    input  logic [71:0] bcd,
    // The backend's request and its result before rounding.
    output logic        req_valid,
    input  logic        req_ready,
    output logic [2:0]  req_op,
    output logic [79:0] req_a,
    output logic [79:0] req_b,
    input  logic        raw_valid,
    input  fes_x87_pkg::raw_t raw,
    // The last operation's result, unrounded: a zero, or a sign, an exponent
    // biased by 16383 and a 67-bit significand whose low three bits are the
    // guard, the round and the sticky. `second` is the other result of a
    // two-result form: 1 the value in `second`, 2 the x operand itself.
    output logic        busy,
    output logic        done,
    output logic        fin_zero,
    output logic        fin_sign,
    output logic signed [17:0] fin_exp,
    output logic [66:0] fin_sig,
    output logic [1:0]  second_mode,
    output logic [79:0] second,
    // FPREM's quotient's low three bits and whether the step was partial;
    // FRNDINT's rounding: inexact, and away from zero (C1).
    output logic [2:0]  prem_q,
    output logic        prem_part,
    output logic        rnd_pe,
    output logic        rnd_c1
);
    import fes_x87_trans_pkg::*;

    typedef enum logic [4:0] {
        S_IDLE, S_INIT, S_FETCH, S_FETCH2, S_DEC, S_RDB, S_RDB2, S_EX, S_ISSUE, S_WAIT, S_WRT, S_NORM, S_TDIV, S_TFIX, S_TW2,
        S_SEC, S_SEC2, S_DONE, S_PFIX, S_PFIX2
    } state_e;
    state_e state;

    // ---- The memories. ----
    logic [8:0]  pc, link;
    logic [39:0] uw_raw, uw;
    logic [36:0] uw_ex;
    logic        xs_r, ys_r;
    logic signed [17:0] xe_r, ye_r;
    logic [9:0]  c_addr;
    logic [79:0] c_q_raw, c_q;
    fes_x87_trans_rom rom (.clk, .pc, .word(uw_raw), .address(c_addr), .constant(c_q_raw));
    // Pipeline the ROM outputs by one clock with no reset or enable so
    // Quartus packs them into the M20K hard output registers (removing the
    // unregistered-RAM launch delay and retiming restriction).
    always_ff @(posedge clk) begin
        uw  <= uw_raw;
        c_q <= c_q_raw;
    end
    (* ramstyle = "M20K, no_rw_check" *) logic [79:0] temps [0:15];
    logic [3:0]  t_raddr, t_waddr_c;
    // Pipeline temps output by one extra clock with no reset or enable so
    // Quartus packs it into the M20K hard output register (2-clock read latency).
    logic [79:0] t_q_raw, t_q, t_wdata_c;
    logic        t_we_c;
    always_ff @(posedge clk) begin
        if (t_we_c) temps[t_waddr_c] <= t_wdata_c;
        t_q_raw <= temps[t_raddr];
        t_q     <= t_q_raw;
    end
    assign second = t_q;

    // ---- The word's fields. ----
    logic [4:0] u_op;
    logic [3:0] u_dst, u_a, u_negf, u_sect;
    logic [1:0] u_bmode, u_secm;
    logic [9:0] u_baddr;
    logic       u_use_e, u_neg;
    assign u_op = uw_ex[4:0];
    assign u_dst = uw_ex[8:5];
    assign u_a = uw_ex[12:9];
    assign u_bmode = uw_ex[14:13];
    assign u_baddr = uw_ex[24:15];
    assign u_use_e = uw_ex[25];
    assign u_neg = uw_ex[26];
    assign u_negf = uw_ex[30:27];
    assign u_secm = uw_ex[32:31];
    assign u_sect = uw_ex[36:33];

    // ---- The state the microprogram sees. ----
    // Disjoint datapath registers share storage:
    //   acc   holds tr_r (S_TDIV/S_PFIX/S_PFIX2/S_TFIX), nr (S_NORM), and fin_sig (S_SEC/S_DONE).
    //   exp_r holds p_e (S_TDIV/S_PFIX/S_PFIX2), ne (S_NORM), and fin_exp (S_SEC/S_DONE).
    //   sign_r holds nsign (S_NORM) and fin_sign (S_SEC/S_DONE).
    //   a_val[63:0] aliases tr_d during S_TDIV; b_val[64:0] aliases p_div during S_TDIV/S_PFIX/S_PFIX2/S_TFIX.
    logic [7:0]         j;
    logic signed [17:0] e, exp_r;
    logic [66:0]        acc;
    logic               sign_r;
    logic               raw_spec_r;
    logic               f_swap, f_sneg, f_cneg, f_c, f_m1;
    logic [1:0]         init_n;
    logic [79:0]        a_val, b_val, b_now;
    logic [15:0]        flags;
    logic               ym_above_q, xm_above_q;
    assign fin_sig = acc;
    assign fin_exp = exp_r;
    assign fin_sign = sign_r;
    always_comb begin
        flags = '0;
        flags[FL_SWAP] = f_swap;
        flags[FL_SNEG] = f_sneg;
        flags[FL_CNEG] = f_cneg;
        flags[FL_TNEG] = f_sneg ^ f_cneg;
        flags[FL_XS] = xs_r;
        flags[FL_YS] = ys_r;
        flags[FL_T32] = xe_r < -18'sd32;
        flags[FL_T68] = xe_r < -18'sd68;
        flags[FL_C] = f_c;
        flags[FL_EZ] = e == 18'sd0;
        flags[FL_EBIG] = e > 18'sd70;
        flags[FL_ESMALL] = e < -18'sd70;
        flags[FL_YGTX] = ye_r > xe_r || (ye_r == xe_r && ym_above_q);
        flags[FL_M1] = f_m1;
        flags[FL_J64] = j == 8'd64;
        flags[FL_X63] = xe_r >= 18'sd63;
    end

    // The constant's address is stable in S_DEC: constant_rom latches it at
    // S_DEC->S_RDB into c_q_raw, and c_q latches c_q_raw at S_RDB->S_RDB2
    // (and stays held through S_RDB2->S_EX), so the constant arrives in S_EX
    // with no extra cycle beyond the M20K-pipelined temporary reads: a
    // temporary is addressed in S_DEC (a) and S_RDB (b), arriving in S_RDB2
    // (a, captured into a_val) and S_EX (b, on t_q).
    // All other states keep u_sect addressed so `second = t_q` is ready on done
    // after S_SEC->S_SEC2->S_DONE.
    logic [3:0] digit;
    assign digit = bcd[4 * 5'(uw[24:19] - BCD_ROW) +: 4];
    assign c_addr = uw[14:13] == 2'd2 ? uw[24:15] + {2'b0, j}
                  : uw[14:13] == 2'd3 ? {uw[24:19], digit} : uw[24:15];
    assign b_now = u_bmode == 2'd0 ? t_q : c_q;
    always_comb begin
        if (state == S_DEC) t_raddr = uw[12:9];
        else if (state == S_RDB) t_raddr = u_baddr[3:0];
        else t_raddr = u_sect;
    end

    // ---- Small combinational helpers. ----
    function automatic logic is_zero(input logic [79:0] v);
        is_zero = v[78:0] == 79'd0;
    endfunction

    // The rest of the reduced argument: the three bits below the window.
    function automatic logic [79:0] rest_of(input logic [2:0] low, input logic signed [17:0] top);
        logic signed [17:0] ex;
        if (low == 3'd0) rest_of = 80'd0;
        else if (low[2]) begin
            ex = top - 18'sd64;
            rest_of = {1'b0, ex[14:0], low, 61'd0};
        end else if (low[1]) begin
            ex = top - 18'sd65;
            rest_of = {1'b0, ex[14:0], low[1:0], 62'd0};
        end else begin
            ex = top - 18'sd66;
            rest_of = {1'b0, ex[14:0], 1'b1, 63'd0};
        end
    endfunction

    logic [7:0]         tr_n;
    logic [2:0]         tr_q;
    logic               prem, p_one, n_tred, n_fin;
    logic [66:0]        divisor;
    assign divisor = prem ? {2'b0, b_val[64:0]} : PM;

    // ---- Shared 69-bit add/sub/compare unit. ----
    logic       fin_backend;
    logic [2:0] fin_kind;
    assign fin_kind = u_dst[2:0];
    assign fin_backend = u_op == U_FIN && fin_kind <= UF_DIV;

    logic       r_inexact, up;
    assign r_inexact = |acc[2:0];
    always_comb begin
        if (u_op != U_ADDRC || rc == 2'd0)
            up = acc[2] && (acc[1] || acc[0] || acc[3]);
        else
            up = r_inexact && (rc == 2'd1 ? sign_r : rc == 2'd2 ? !sign_r : 1'b0);
    end
    // Carry out of acc[66:3] + up computed directly from acc without waiting
    // on the 69-bit shared adder (breaks add_830 -> add_834 series chain).
    logic wrt_carry;
    assign wrt_carry = (&acc[66:3]) && up;

    logic [63:0] lspl_m;
    assign lspl_m = u_a[0] ? xm : b_now[63:0];

    logic [68:0] wide_a, wide_b, wide_res;
    logic        wide_sub;
    always_comb begin
        wide_sub = 1'b1;
        wide_a = {1'b0, acc, a_val[63]};
        wide_b = {2'b0, divisor};
        case (state)
            S_INIT: begin
                wide_a = {5'd0, ym};
                wide_b = {5'd0, xm};
            end
            S_WRT: begin
                wide_sub = 1'b0;
                wide_a = {5'd0, acc[66:3]};
                wide_b = {68'd0, up};
            end
            S_TFIX, S_PFIX2: begin
                wide_a = {2'b0, divisor};
                wide_b = {2'b0, acc};
            end
            S_EX: begin
                if (u_op == U_CMP) begin
                    wide_a = {5'd0, a_val[63:0]};
                    wide_b = {5'd0, b_now[63:0]};
                end else if (u_op == U_LSPL) begin
                    wide_a = {5'd0, SQRT2};
                    wide_b = {5'd0, lspl_m};
                end else if (u_op == U_FIN && fin_kind == UF_BELOW) begin
                    wide_a = {5'd0, a_val[63:0]};
                    wide_b = 69'd1;
                end
            end
            default: ;
        endcase
        wide_res = wide_sub ? wide_a - wide_b : wide_a + wide_b;
    end
    wire tr_ge = !wide_res[68];
    wire tr_diff_nz = wide_res[67:0] != 68'd0;
    wire lspl_gt = wide_res[68];

    // ---- Two shared 18-bit exponent add/sub units. ----
    logic signed [17:0] exp_a2, exp_b2, exp_add2;
    logic               exp_sub2;
    always_comb begin
        exp_a2 = $signed({3'b0, b_now[78:64]});
        exp_b2 = 18'sd16383;
        exp_sub2 = 1'b1;
        if (state == S_EX && (u_op == U_TRED || u_op == U_PREM || u_op == U_FIN)) begin
            exp_a2 = xe_r;
            exp_b2 = 18'sd16383;
            exp_sub2 = 1'b0;
        end
        exp_add2 = exp_sub2 ? exp_a2 - exp_b2 : exp_a2 + exp_b2;
    end

    logic signed [17:0] exp_a1, exp_b1, exp_add1;
    logic               exp_sub1;
    always_comb begin
        exp_a1 = xe_r;
        exp_b1 = 18'sd16383;
        exp_sub1 = 1'b0;
        case (state)
            S_INIT: begin
                exp_a1 = init_n == 2'd0 ? xe_r : ye_r;
                exp_b1 = 18'sd16383;
            end
            S_WRT: begin
                if (u_op == U_FIN) begin
                    exp_a1 = exp_r;
                    exp_b1 = u_use_e ? e : 18'sd0;
                end else begin
                    exp_a1 = exp_r;
                    exp_b1 = {17'd0, wrt_carry};
                end
            end
            S_NORM: begin
                exp_a1 = exp_r;
                exp_b1 = 18'sd1;
                exp_sub1 = 1'b1;
            end
            S_EX: begin
                case (u_op)
                    U_SCALE: begin
                        exp_a1 = $signed({3'b0, b_now[78:64]});
                        exp_b1 = e;
                        exp_sub1 = u_a[0];
                    end
                    U_LO: begin
                        exp_a1 = $signed({3'b0, b_now[78:64]});
                        exp_b1 = 18'sd21;
                        exp_sub1 = 1'b1;
                    end
                    U_LSPL: begin
                        exp_a1 = u_a[0] ? xe_r : exp_add2;
                        exp_b1 = 18'sd1;
                    end
                    U_SETE: begin
                        exp_a1 = u_a[2:0] == 3'd2 ? ye_r : xe_r;
                        exp_b1 = u_a[2:0] == 3'd2 ? xe_r : ye_r;
                        exp_sub1 = u_a[2:0] == 3'd2 || u_a[2:0] == 3'd3;
                    end
                    U_TRED: begin
                        exp_a1 = xe_r;
                        exp_b1 = 18'sd68;
                    end
                    U_PREM: begin
                        exp_a1 = xe_r;
                        exp_b1 = ye_r;
                        exp_sub1 = 1'b1;
                    end
                    U_FIN: begin
                        exp_a1 = fin_kind == UF_X ? exp_add2 : $signed({3'b0, a_val[78:64]});
                        exp_b1 = u_use_e ? e : 18'sd0;
                    end
                    default: ;
                endcase
            end
            default: ;
        endcase
        exp_add1 = exp_sub1 ? exp_a1 - exp_b1 : exp_a1 + exp_b1;
    end
    logic signed [17:0] prem_d;
    logic [6:0]         prem_n;
    assign prem_d = exp_add1;
    assign prem_n = prem_d >= 18'sd64 ? (7'd32 | {2'b0, prem_d[4:0]}) : prem_d < 18'sd0 ? 7'd0 : 7'(prem_d[6:0]);

    // The backend's unrounded result, rounded to nearest even at 64 bits --
    // or, for ADDRC, under the control word's RC.
    logic [79:0] rounded;
    always_comb begin
        logic [63:0] sum;
        sum = wide_res[63:0];
        if (raw_spec_r) rounded = b_val;
        else if (acc == 67'd0) rounded = {sign_r, 79'd0};
        else rounded = {sign_r, exp_add1[14:0], wrt_carry ? 64'h8000_0000_0000_0000 : sum};
    end

    // y truncated toward zero, for FSCALE.
    logic signed [17:0] y_trunc;
    always_comb begin
        logic [15:0] whole;
        whole = ym[63:48] >> (4'd15 - ye_r[3:0]);
        if (ym == 64'd0 || ye_r < 18'sd0) y_trunc = 18'sd0;
        else if (ye_r >= 18'sd16) y_trunc = ys_r ? -18'sd36000 : 18'sd36000;
        else y_trunc = ys_r ? -$signed({2'b0, whole}) : $signed({2'b0, whole});
    end

    // ---- The single-clock operations. ----
    logic [79:0]        simple;
    logic signed [17:0] b_exp;       // b's unbiased exponent
    logic [8:0]         b_top;
    logic [3:0]         idx_shift;
    logic [9:0]         idx_shifted;
    logic [8:0]         idx_whole;
    always_comb begin
        b_exp = exp_add2;
        b_top = b_now[63:55];
        // J = round(|b| 2^k): one 10-bit shift yields quotient and round bit.
        idx_shift = 4'(18'sd8 - 18'($signed({14'b0, u_dst})) - b_exp);
        idx_shifted = {b_top, 1'b0} >> idx_shift;
        idx_whole = idx_shifted[9:1] + {8'd0, idx_shifted[0]};
        case (u_op)
            U_NEG: simple = {!b_now[79], b_now[78:0]};
            U_ABS: simple = {1'b0, b_now[78:0]};
            U_HI: simple = {b_now[79:43], 43'd0};
            U_SCALE: simple = is_zero(b_now) ? b_now : {b_now[79], exp_add1[14:0], b_now[63:0]};
            default: simple = b_now;
        endcase
    end

    // ---- Combinational temp-RAM write port (eliminates 85-bit staging FF). ----
    always_comb begin
        t_we_c = 1'b0;
        t_waddr_c = u_dst;
        t_wdata_c = simple;
        if (!reset && !cancel) begin
            case (state)
                S_INIT: begin
                    t_we_c = 1'b1;
                    t_waddr_c = {2'b0, init_n};
                    case (init_n)
                        2'd0: t_wdata_c = {xs_r, exp_add1[14:0], xm};
                        2'd1: t_wdata_c = {ys_r, exp_add1[14:0], ym};
                        2'd2: t_wdata_c = {xs_r, 15'h3fff, xm};
                        default: t_wdata_c = {ys_r, 15'h3fff, ym};
                    endcase
                end
                S_EX: begin
                    case (u_op)
                        U_MOV, U_NEG, U_ABS, U_HI, U_SCALE: begin
                            t_we_c = 1'b1;
                            t_waddr_c = u_dst;
                            t_wdata_c = simple;
                        end
                        U_LO: if (b_now[42:0] == 43'd0) begin
                            t_we_c = 1'b1;
                            t_waddr_c = u_dst;
                            t_wdata_c = {b_now[79], 79'd0};
                        end
                        U_ITOF: if (e == 18'sd0) begin
                            t_we_c = 1'b1;
                            t_waddr_c = u_dst;
                            t_wdata_c = 80'd0;
                        end
                        U_LSPL: begin
                            t_we_c = 1'b1;
                            t_waddr_c = u_dst;
                            t_wdata_c = {1'b0, lspl_gt ? 15'h3ffe : 15'h3fff, lspl_m};
                        end
                        U_TRED: if (xe_r < -18'sd1) begin
                            t_we_c = 1'b1;
                            t_waddr_c = 4'd4;
                            t_wdata_c = {1'b0, exp_add2[14:0], xm};
                        end
                        default: ;
                    endcase
                end
                S_WRT: if (u_op != U_FIN) begin
                    t_we_c = 1'b1;
                    t_waddr_c = u_dst;
                    t_wdata_c = rounded;
                end
                S_NORM: if (!(n_fin && acc[66]) && (acc[66] || acc == 67'd0)) begin
                    t_we_c = 1'b1;
                    t_waddr_c = n_tred ? 4'd4 : u_dst;
                    t_wdata_c = acc == 67'd0 ? 80'd0 : {sign_r, exp_r[14:0], acc[66:3]};
                end
                S_TW2: begin
                    t_we_c = 1'b1;
                    t_waddr_c = 4'd5;
                    t_wdata_c = rest_of(acc[2:0], exp_r);
                end
                default: ;
            endcase
        end
    end

    // ---- The request. ----
    assign req_valid = state == S_ISSUE;
    assign req_a = {a_val[79] ^ (u_op == U_RSUB), a_val[78:0]};
    assign req_b = b_val;
    always_comb begin
        logic [4:0] what;
        what = u_op == U_FIN ? (fin_kind == UF_ADD ? U_ADD : fin_kind == UF_SUB ? U_SUB
                                : fin_kind == UF_MUL ? U_MUL : U_DIV) : u_op;
        req_op = what == U_MUL ? 3'(fes_x87_pkg::OP_MUL) : what == U_DIV ? 3'(fes_x87_pkg::OP_DIV)
               : (what == U_ADD || what == U_ADDRC || what == U_RSUB) ? 3'(fes_x87_pkg::OP_ADD) : 3'(fes_x87_pkg::OP_SUB);
    end

    assign busy = state != S_IDLE;
    logic negate;
    assign negate = u_neg && flags[u_negf];

    always_ff @(posedge clk) begin
        done <= 1'b0;
        if (reset || cancel) begin
            state <= S_IDLE;
        end else begin
            case (state)
                S_IDLE: if (start) begin
                    pc <= entry_of(instruction);
                    init_n <= 2'd0;
                    xs_r <= xs;
                    xe_r <= xe;
                    ys_r <= ys;
                    ye_r <= ye;
                    e <= 18'sd0;
                    j <= 8'd0;
                    f_swap <= 1'b0;
                    f_sneg <= 1'b0;
                    f_cneg <= 1'b0;
                    f_c <= 1'b0;
                    f_m1 <= 1'b0;
                    prem <= 1'b0;
                    prem_q <= 3'd0;
                    prem_part <= 1'b0;
                    rnd_pe <= 1'b0;
                    rnd_c1 <= 1'b0;
                    n_fin <= 1'b0;
                    second_mode <= 2'd0;
                    state <= S_INIT;
                end
                // x, y, and each one's significand at exponent 0, signed.
                S_INIT: begin
                    if (init_n == 2'd0) begin
                        ym_above_q <= !wide_res[68] && (wide_res[63:0] != 64'd0);
                        xm_above_q <= wide_res[68];
                    end
                    init_n <= init_n + 2'd1;
                    if (init_n == 2'd3) state <= S_FETCH;
                end
                // The word for `pc` leaves program_rom in S_FETCH2 and its
                // output register in S_DEC, so a taken branch costs two clocks.
                S_FETCH:  state <= S_FETCH2;
                S_FETCH2: state <= S_DEC;
                S_DEC: begin
                    uw_ex <= uw[36:0];
                    state <= S_RDB;
                end
                S_RDB:    state <= S_RDB2;
                S_RDB2: begin
                    a_val <= t_q;
                    state <= S_EX;
                end
                S_EX: begin
                    pc <= pc + 9'd1;
                    state <= S_FETCH;
                    case (u_op)
                        U_ADD, U_SUB, U_RSUB, U_MUL, U_DIV, U_ADDRC: begin
                            b_val <= b_now;
                            pc <= pc;
                            state <= S_ISSUE;
                        end
                        U_MOV, U_NEG, U_ABS, U_HI, U_SCALE: ;
                        U_LO: begin
                            if (b_now[42:0] != 43'd0) begin
                                acc <= {b_now[42:0], 24'd0};
                                exp_r <= exp_add1;
                                sign_r <= b_now[79];
                                n_tred <= 1'b0;
                                pc <= pc;
                                state <= S_NORM;
                            end
                        end
                        U_ITOF: begin
                            if (e != 18'sd0) begin
                                acc <= {e[17] ? 17'(-e) : 17'(e), 50'd0};
                                exp_r <= 18'sd16383 + 18'sd16;
                                sign_r <= e[17];
                                n_tred <= 1'b0;
                                pc <= pc;
                                state <= S_NORM;
                            end
                        end
                        U_TIDX: j <= is_zero(b_now) ? 8'd0 : idx_whole[7:0];
                        U_LSPL: begin
                            e <= lspl_gt ? exp_add1 : (u_a[0] ? xe_r : b_exp);
                            f_m1 <= lspl_m == 64'h8000_0000_0000_0000;
                        end
                        U_SETE: begin
                            case (u_a[2:0])
                                3'd0: e <= xe_r;
                                3'd1: e <= ye_r;
                                3'd2, 3'd3, 3'd4: e <= exp_add1;
                                3'd6: e <= y_trunc;
                                default: e <= 18'sd0;
                            endcase
                        end
                        U_CMP: f_c <= (a_val[78:64] < b_now[78:64]) || (a_val[78:64] == b_now[78:64] && wide_res[68]);
                        U_TRED: begin
                            pc <= pc;
                            if (xe_r >= -18'sd1) begin
                                acc <= 67'd0;
                                a_val[63:0] <= xm;
                                tr_q <= 3'd0;
                                tr_n <= 8'(exp_add1[7:0]);
                                state <= S_TDIV;
                            end else begin
                                f_swap <= 1'b0;
                                f_sneg <= xs_r;
                                f_cneg <= 1'b0;
                                acc <= 67'd0;
                                state <= S_TW2;
                            end
                        end
                        U_PREM: begin
                            pc <= pc;
                            // Load b_val unconditionally (S_SEC never reads it) and compare xe_r < ye_r directly
                            // so prem_d / xm_above_q stay off b_val's 80-bit clock-enable and data-mux paths.
                            b_val[64:0] <= (xe_r < ye_r) ? {ym, 1'b0} : {1'b0, ym};
                            if (ye_r == 18'sd16384 || prem_d < -18'sd1 || (prem_d == -18'sd1 && !(u_a[0] && xm_above_q))) begin
                                fin_zero <= 1'b0;
                                sign_r <= xs_r;
                                exp_r <= exp_add2;
                                acc <= {xm, 3'b000};
                                state <= S_SEC;
                            end else begin
                                prem <= 1'b1;
                                p_one <= u_a[0] && prem_d < 18'sd64;
                                prem_part <= prem_d >= 18'sd64;
                                exp_r <= exp_add2 - {11'd0, prem_n};
                                acc <= 67'd0;
                                a_val[63:0] <= xm;
                                tr_q <= 3'd0;
                                tr_n <= {2'b01, prem_n[5:0]};
                                state <= S_TDIV;
                            end
                        end
                        U_BR: if (flags[u_a] == u_dst[0]) pc <= u_baddr[8:0];
                        U_JMP: pc <= u_baddr[8:0];
                        U_CALL: begin
                            link <= pc + 9'd1;
                            pc <= u_baddr[8:0];
                        end
                        U_RET: pc <= link;
                        U_FIN: begin
                            pc <= pc;
                            second_mode <= u_secm;
                            b_val <= b_now;
                            if (fin_backend) begin
                                state <= S_ISSUE;
                            end else begin
                                fin_zero <= is_zero(a_val);
                                sign_r <= a_val[79] ^ negate;
                                exp_r <= exp_add1;
                                acc <= {a_val[63:0], 3'b000};
                                if (fin_kind == UF_X) begin
                                    fin_zero <= 1'b0;
                                    sign_r <= xs_r ^ negate;
                                    acc <= {xm, 3'b000};
                                end
                                if (fin_kind == UF_ABOVE) acc <= {a_val[63:0], 3'b001};
                                if (fin_kind == UF_BELOW) begin
                                    if (a_val[62:0] == 63'd0) begin
                                        exp_r <= exp_add1 - 18'sd1;
                                        acc <= {64'hffff_ffff_ffff_ffff, 3'b110};
                                    end else
                                        acc <= {wide_res[63:0], 3'b111};
                                end
                                state <= S_SEC;
                            end
                        end
                        default: ;
                    endcase
                end
                S_ISSUE: if (req_ready) state <= S_WAIT;
                S_WAIT: if (raw_valid) begin
                    acc        <= raw.significand;
                    exp_r      <= raw.exponent;
                    sign_r     <= raw.sign;
                    raw_spec_r <= raw.special;
                    b_val      <= raw.value;
                    state      <= S_WRT;
                end
                S_WRT: begin
                    if (u_op == U_FIN) begin
                        fin_zero <= raw_spec_r || acc == 67'd0;
                        sign_r   <= (raw_spec_r ? b_val[79] : sign_r) ^ negate;
                        exp_r    <= exp_add1;
                        state    <= S_SEC;
                    end else begin
                        if (u_op == U_ADDRC) begin
                            rnd_pe <= r_inexact;
                            rnd_c1 <= up;
                        end
                        pc    <= pc + 9'd1;
                        state <= S_FETCH;
                    end
                end
                S_NORM: begin
                    if (n_fin && acc[66]) begin
                        fin_zero <= 1'b0;
                        state <= S_SEC;
                    end else if (acc[66] || acc == 67'd0) begin
                        if (n_tred) state <= S_TW2;
                        else begin
                            pc <= pc + 9'd1;
                            state <= S_FETCH;
                        end
                    end else begin
                        acc <= {acc[65:0], 1'b0};
                        exp_r <= exp_add1;
                    end
                end
                S_TDIV: begin
                    acc <= tr_ge ? wide_res[66:0] : {acc[65:0], a_val[63]};
                    tr_q <= {tr_q[1:0], tr_ge};
                    a_val[63:0] <= {a_val[62:0], 1'b0};
                    tr_n <= tr_n - 8'd1;
                    if (tr_n == 8'd1) state <= prem ? S_PFIX : S_TFIX;
                end
                S_PFIX: begin
                    logic rup;
                    rup = p_one && tr_ge && (tr_diff_nz || tr_q[0]);
                    prem_q <= tr_q + 3'(rup);
                    sign_r <= xs_r ^ rup;
                    if (rup) begin
                        state <= S_PFIX2;
                    end else if (acc[63:0] == 64'd0) begin
                        fin_zero <= 1'b1;
                        state <= S_SEC;
                    end else begin
                        acc <= {acc[63:0], 3'b000};
                        n_tred <= 1'b0;
                        n_fin <= 1'b1;
                        state <= S_NORM;
                    end
                end
                S_PFIX2: begin
                    if (wide_res[63:0] == 64'd0) begin
                        fin_zero <= 1'b1;
                        state <= S_SEC;
                    end else begin
                        acc <= {wide_res[63:0], 3'b000};
                        n_tred <= 1'b0;
                        n_fin <= 1'b1;
                        state <= S_NORM;
                    end
                end
                S_TFIX: begin
                    acc <= tr_q[0] ? wide_res[66:0] : acc;
                    exp_r <= 18'sd16382;
                    sign_r <= 1'b0;
                    n_tred <= 1'b1;
                    f_swap <= tr_q[1] ^ tr_q[0];
                    f_sneg <= tr_q[2] ^ xs_r;
                    f_cneg <= tr_q[2] ^ tr_q[1];
                    state <= S_NORM;
                end
                S_TW2: begin
                    pc <= pc + 9'd1;
                    state <= S_FETCH;
                end
                S_SEC:  state <= S_SEC2;
                S_SEC2: begin
                    done <= 1'b1;
                    state <= S_DONE;
                end
                S_DONE: state <= S_IDLE;
                default: state <= S_IDLE;
            endcase
        end
    end

    // synthesis translate_off
    // Every intermediate stays inside the normal range by construction; this
    // is what makes that a checked claim in every simulation.
    always_ff @(posedge clk)
        if (state == S_WAIT && raw_valid && u_op != U_FIN && !raw.special && raw.significand != 67'd0
            && (raw.exponent < 18'sd1 || raw.exponent > 18'sd32766))
            $fatal(1, "fes_x87_trans: an intermediate result left the normal range at word %0d", pc);
    // synthesis translate_on
endmodule

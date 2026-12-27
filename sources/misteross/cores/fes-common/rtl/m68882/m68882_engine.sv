// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68882: the arithmetic. One instruction at a time: `start` begins it, `done` is high for one
// clock at its end, and the results stay until the next one. README.md has the overview.
//
// A number is a sign, an 18-bit exponent with the bias of the extended format and an 80-bit
// significand whose top bit is set unless the number is zero. The lowest bit is sticky: it is set
// when something was lost behind it. So the 16 bits behind an extended significand are enough to
// round the results of the basic operations exactly.
//
// Everything beyond one operation is a microprogram (m68882_rom.sv, written by sim/m68882/ucode.py).
module m68882_engine (
    input  logic        clk,
    input  logic        rst,             // also stops an instruction
    input  logic        start,
    input  logic [2:0]  kind,
    input  logic [2:0]  fmt,             // of the operand in memory, as in the command word
    input  logic [2:0]  src, dst,        // registers; dst is also the source of a store
    input  logic [6:0]  opmode,          // or the offset of FMOVECR
    input  logic [95:0] operand,         // from memory, at the left-hand end
    input  logic [6:0]  kfactor,
    input  logic [1:0]  prec, mode,      // FPCR
    input  logic        en_snan, en_operr, en_dz,
    output logic        busy, done,

    output logic        set_cc, set_quotient,
    output logic [3:0]  cc,              // N Z I NAN
    output logic [7:0]  quotient,
    output logic [6:0]  exc,             // SNAN OPERR OVFL UNFL DZ INEX2 INEX1
    output logic [95:0] result,          // of a store, at the left-hand end
    output logic [79:0] exceptional,     // the exceptional operand of a state frame

    // The registers, for FMOVEM while nothing runs.
    input  logic [2:0]  reg_sel,
    input  logic        reg_we,
    input  logic [79:0] reg_d,
    output logic [79:0] reg_q
);
    typedef struct packed { logic s; logic [14:0] e; logic [63:0] m; } extended_t;
    localparam logic [2:0] K_REG = 3'd0, K_MEM = 3'd1, K_CONST = 3'd2, K_STORE = 3'd3, K_CLEAR = 3'd4;
    localparam logic signed [17:0] BIAS = 18'sd16383;
    localparam logic [2:0] F_L = 3'd0, F_S = 3'd1, F_X = 3'd2, F_P = 3'd3, F_W = 3'd4, F_D = 3'd5, F_B = 3'd6, F_PD = 3'd7;

    typedef struct packed { logic s; logic signed [17:0] e; logic [79:0] m; } num_t;
    typedef enum logic [4:0] {
        S_IDLE, S_CLEAR, S_SRC, S_SRC_N, S_SRC_W, S_DST, S_DST_N, S_DST_W, S_SPECIAL,
        S_READ, S_CONST, S_EXEC, S_SHIFT, S_ADD, S_NORM, S_WRITE, S_MUL2, S_MUL3, S_STEP, S_DIGITS,
        S_ROUND, S_ROUND2, S_RESULT, S_KWAIT, S_KTAKE, S_PACK, S_DONE, S_JUMP
    } state_t;
    typedef enum logic [4:0] {
        O_ADD, O_MUL, O_DIV, O_SQRT, O_MOD, O_INT, O_MOV, O_XS, O_SCI, O_SCN, O_EXPO, O_NTOF, O_MANT,
        O_NADD, O_BCDI, O_BCDO, O_BR, O_CALL, O_RET, O_STC, O_LDC
    } op_t;
    typedef struct packed {
        op_t op; logic [4:0] dst, a; logic [1:0] sa; logic [8:0] b; logic sb, idx, last;
        logic none, compare, quot, sgl, jam; logic [8:0] imm;
    } word_t;
    typedef enum logic [1:0] {W_ADD, W_INT, W_ROUND} flow_t;

    state_t st, ret;
    num_t   x, y, z, other;              // operands, result, the sine while the cosine is written
    logic [63:0] n;                      // the integer: quotients, table indexes, digits
    logic [8:0]  pc, link0, link1;
    word_t  word, uw;
    logic [67:0] digits;
    logic [15:0] exp_digits;
    logic        exp_s, n_big, wr, was_tiny, over;
    logic   store;
    logic   pin;                         // the operand is still being converted from decimal
    logic   second;                      // the result is FSINCOS's cosine
    logic   micro;                       // uw belongs to this instruction
    logic   src_z, dst_z, src_i, dst_i, src_n, dst_n, src_q, dst_q, src_s, dst_s;   // zero, infinity, NaN, quiet; sign
    logic [6:0] op;
    logic [2:0] f, rs, rd;
    logic [95:0] mem;
    logic   from_mem;

    // Registers: 0-7 are FP0 to FP7, the rest belongs to the microprogram. -----------------
    logic        we;
    logic [4:0]  wa, ra, rb;
    num_t        wd, qa, qb;
    m68030_ram #(.WORDS(32), .WIDTH(99)) file_a (.clk, .we, .wa, .ra, .d(wd), .q(qa));
    m68030_ram #(.WORDS(32), .WIDTH(99)) file_b (.clk, .we, .wa, .ra(rb), .d(wd), .q(qb));
    logic [98:0] constant;
    logic [7:0]  constant_at;
    m68882_ucode     ucode (.clk, .at(pc), .word);
    m68882_constants constants (.clk, .at(constant_at), .value(constant));
    assign constant_at = st == S_SPECIAL || st == S_IDLE ? fixed_at : word.b[7:0] | (word.idx ? {3'd0, n[4:0]} : 8'd0);
    assign reg_q = {qa.s, qa.e[14:0], qa.m[79:16]};

    // The operand in memory. ---------------------------------------------------------------
    num_t        u;
    logic        u_z, u_i, u_n, u_q, u_int, u_dec;
    logic [63:0] u_n64;
    num_t        raw_x;                  // a register
    assign raw_x = st == S_DST ? qb : qa;
    always_comb begin
        u = '0; u_i = 1'b0; u_n = 1'b0; u_int = 1'b0; u_dec = 1'b0;
        u_n64 = {{32{mem[95]}}, mem[95:64]};
        u.s = mem[95];
        case (f)
            F_L:     u_int = 1'b1;
            F_W:     begin u_int = 1'b1; u_n64 = {{48{mem[95]}}, mem[95:80]}; end
            F_B:     begin u_int = 1'b1; u_n64 = {{56{mem[95]}}, mem[95:88]}; end
            F_S: begin
                u.m = {mem[94:87] != 0, mem[86:64], 56'd0}; u.e = mem[94:87] == 0 ? 18'h3F81 : 18'h3F80 + {10'd0, mem[94:87]};
                u_i = &mem[94:87] && mem[86:64] == 0; u_n = &mem[94:87] && mem[86:64] != 0;
            end
            F_D: begin
                u.m = {mem[94:84] != 0, mem[83:32], 27'd0}; u.e = mem[94:84] == 0 ? 18'h3C01 : 18'h3C00 + {7'd0, mem[94:84]};
                u_i = &mem[94:84] && mem[83:32] == 0; u_n = &mem[94:84] && mem[83:32] != 0;
            end
            F_X: begin
                u.m = {mem[63:0], 16'd0}; u.e = {3'd0, mem[94:80]};
                u_i = &mem[94:80] && mem[62:0] == 0; u_n = &mem[94:80] && mem[62:0] != 0;
            end
            default: begin
                u_dec = 1'b1; u.m = {1'b1, 79'd0}; u.e = BIAS;
                if (&mem[94:80]) begin
                    u_dec = 1'b0; u.m = {mem[63:0], 16'd0};
                    u_i = mem[63:0] == 0; u_n = mem[63:0] != 0;
                end else if (mem[67:0] == 0) begin u_dec = 1'b0; u.m = '0; end
            end
        endcase
        if (!from_mem || st == S_DST) begin
            u = raw_x; u_int = 1'b0; u_dec = 1'b0;
            u_i = &raw_x.e[14:0] && raw_x.m[78:16] == 0; u_n = &raw_x.e[14:0] && raw_x.m[78:16] != 0;
        end
        if (u_n || u_i) u.e = 18'h07FFF;
        if (u_i) u.m = '0;
        u_q = u.m[78];
        u_z = !u_n && !u_i && !u_int && u.m == 0;
        if (u_z) u.e = '0;
    end

    // What the instruction does with zeros, infinities, NaNs and operands outside its domain. ----
    logic        dyadic, sp;             // sp: no arithmetic
    logic        sp_operr, sp_dz;
    typedef enum logic [2:0] {V_NAN, V_S, V_D, V_INF, V_ZERO, V_CONST} value_t;
    value_t      sp_v;
    logic        sp_s;
    logic [7:0]  sp_const, fixed_at;
    wire         sd = x.s ^ y.s;         // in S_SPECIAL x is the source and y the destination
    wire         above1 = x.e >= BIAS && !(x.e == BIAS && x.m[78:0] == 0);      // |source| > 1
    wire         is1 = x.e == BIAS && x.m[78:0] == 0;
    localparam logic [7:0] A_ONE = 8'd94, A_PIO2 = 8'd95;
    assign dyadic = op[6:3] == 4'b0100 || op == 7'h28 || op == 7'h38;
    always_comb begin
        sp = 1'b0; sp_operr = 1'b0; sp_dz = 1'b0; sp_v = V_S; sp_s = x.s; sp_const = A_ONE;
        if (src_n || (dyadic && dst_n)) begin sp = 1'b1; sp_v = dyadic && dst_n ? V_D : V_S; end
        else case (op) inside
            7'h00, 7'h18, 7'h1A, 7'h3A, 7'h01, 7'h03: if (src_i || src_z) begin
                sp = 1'b1; sp_v = V_S; sp_s = op == 7'h18 ? 1'b0 : x.s ^ (op == 7'h1A);
            end
            7'h04: if (x.s && !src_z) sp_operr = 1'b1; else sp = src_i || src_z;
            7'h02: sp = src_i || src_z;
            7'h06: if (x.s && (src_i || above1)) sp_operr = 1'b1;
                   else if (x.s && is1) begin sp_dz = 1'b1; sp_v = V_INF; sp_s = 1'b1; end
                   else sp = src_i || src_z;
            7'h08: if (src_i && x.s) begin sp = 1'b1; sp_v = V_CONST; end else sp = src_i || src_z;
            7'h09: if (src_i) begin sp = 1'b1; sp_v = V_CONST; end else sp = src_z;
            7'h0A: if (src_i) begin sp = 1'b1; sp_v = V_CONST; sp_const = A_PIO2; end else sp = src_z;
            7'h0C: if (src_i || above1) sp_operr = 1'b1; else sp = src_z;
            7'h0D: if (src_i || above1) sp_operr = 1'b1;
                   else if (is1) begin sp_dz = 1'b1; sp_v = V_INF; end
                   else sp = src_z;
            7'h0E, 7'h0F: if (src_i) sp_operr = 1'b1; else sp = src_z;
            7'h1D: if (src_i) sp_operr = 1'b1; else if (src_z) begin sp = 1'b1; sp_v = V_CONST; sp_s = 1'b0; end
            7'b0110???: if (src_i) sp_operr = 1'b1; else if (src_z) sp = 1'b1;
            7'h10, 7'h11, 7'h12:
                   if (src_z) begin sp = 1'b1; sp_v = V_CONST; sp_s = 1'b0; end
                   else if (src_i) begin sp = 1'b1; sp_v = x.s ? V_ZERO : V_S; sp_s = 1'b0; end
            7'h14, 7'h15, 7'h16:
                   if (src_z) begin sp_dz = 1'b1; sp_v = V_INF; sp_s = 1'b1; end
                   else if (x.s) sp_operr = 1'b1;
                   else sp = src_i;
            7'h19: if (src_z) begin sp = 1'b1; sp_v = V_CONST; sp_s = 1'b0; end
                   else if (src_i) begin sp = 1'b1; sp_v = V_INF; sp_s = 1'b0; end
            7'h1C: sp_operr = src_i || (above1 && !src_z);
            7'h1E, 7'h1F: if (src_i) sp_operr = 1'b1; else sp = src_z;
            7'h20, 7'h24: begin
                sp_s = sd;
                if ((src_z && dst_z) || (src_i && dst_i)) sp_operr = 1'b1;
                else if (dst_i || src_z) begin sp = 1'b1; sp_v = V_INF; sp_dz = !dst_i; end
                else if (src_i || dst_z) begin sp = 1'b1; sp_v = V_ZERO; end
            end
            7'h23, 7'h27: begin
                sp_s = sd;
                if ((src_z && dst_i) || (src_i && dst_z)) sp_operr = 1'b1;
                else if (dst_i || src_i) begin sp = 1'b1; sp_v = V_INF; end
                else if (src_z || dst_z) begin sp = 1'b1; sp_v = V_ZERO; end
            end
            7'h22, 7'h28:
                if (src_i && dst_i && sd == (op == 7'h22)) sp_operr = 1'b1;
                else if (dst_i || src_i) begin sp = 1'b1; sp_v = V_INF; sp_s = dst_i ? y.s : x.s ^ (op == 7'h28); end
            7'h21, 7'h25: if (src_z || dst_i) sp_operr = 1'b1; else if (src_i || dst_z) begin sp = 1'b1; sp_v = V_D; sp_s = y.s; end
            7'h26: if (src_i) sp_operr = 1'b1; else if (dst_i || dst_z || src_z) begin sp = 1'b1; sp_v = V_D; sp_s = y.s; end
            default: ;
        endcase
        if (sp_operr) begin sp = 1'b1; sp_v = V_NAN; sp_s = 1'b0; end
        if (sp_dz) sp = 1'b1;
    end
    // FCMP with an infinity or two zeros.
    wire cmp_special = op == 7'h38 && !src_n && !dst_n && (src_i || dst_i || (src_z && dst_z));
    wire cmp_equal   = (src_z && dst_z) || (src_i && dst_i && !sd);

    // FMOVECR: the offset picks a constant.
    logic known;
    always_comb begin
        known = 1'b1; fixed_at = sp_const;
        if (st != S_SPECIAL)
            case (opmode) inside
                7'h00: fixed_at = 8'd96;
                7'h0B: fixed_at = 8'd97;
                7'h0C: fixed_at = 8'd98;
                7'h0D: fixed_at = 8'd99;
                7'h0E: fixed_at = 8'd100;
                7'h30: fixed_at = 8'd101;
                7'h31: fixed_at = 8'd102;
                7'h32: fixed_at = A_ONE;
                [7'h33:7'h3F]: fixed_at = 8'd81 + {1'b0, opmode - 7'h33};
                default: known = 1'b0;
            endcase
    end

    // Addition and the shifts that rounding shares with it. ----------------------------------
    flow_t flow;
    num_t  big;                          // the larger operand, or the exponent of the result
    logic [79:0] low;                    // what is shifted right
    logic [6:0]  gap;
    logic        sub, zero_s, inexact;
    logic [80:0] sum;

    function automatic logic [79:0] shift_right(input logic [79:0] v, input logic [6:0] d);
        logic [79:0] r, lost;
        r = v >> d; lost = v & ~({80{1'b1}} << d);
        shift_right = {r[79:1], r[0] | (|lost)};
    endfunction
    function automatic logic [6:0] far(input logic signed [18:0] d);
        far = d > 19'sd100 ? 7'd100 : d[6:0];
    endfunction

    wire signed [18:0] e_diff = {x.e[17], x.e} - {y.e[17], y.e};
    wire x_none = !x.m[79], y_none = !y.m[79];
    wire y_big = x_none || (!y_none && (e_diff < 0 || (e_diff == 0 && y.m > x.m)));

    // Rounding. ---------------------------------------------------------------------------
    logic [1:0] rnd;                     // the rounding mode in use
    logic [1:0] to;                      // 0 extended, 1 single, 2 double
    logic       wide;                    // the exponents of the extended format, whatever the significand
    logic signed [17:0] e_min, e_max;
    wire  tiny = z.e < e_min;
    assign e_min = wide || to == 2'd0 ? 18'sd0 : to == 2'd1 ? 18'sh03F81 : 18'sh03C01;
    assign e_max = wide || to == 2'd0 ? 18'sh07FFE : to == 2'd1 ? 18'sh0407E : 18'sh043FE;
    logic [79:0] keep;
    logic [80:0] step;
    logic        half, rest, lsb, up;
    always_comb begin
        case (to)
            2'd0:    begin keep = {{64{1'b1}}, 16'd0}; step = 81'd1 << 16; half = low[15]; rest = |low[14:0]; lsb = low[16]; end
            2'd1:    begin keep = {{24{1'b1}}, 56'd0}; step = 81'd1 << 56; half = low[55]; rest = |low[54:0]; lsb = low[56]; end
            default: begin keep = {{53{1'b1}}, 27'd0}; step = 81'd1 << 27; half = low[26]; rest = |low[25:0]; lsb = low[27]; end
        endcase
        if (flow == W_INT) begin keep = {{78{1'b1}}, 2'd0}; step = 81'd4; half = low[1]; rest = low[0]; lsb = low[2]; end
        case (rnd)
            2'd0:    up = half && (rest || lsb);
            2'd1:    up = 1'b0;
            2'd2:    up = big.s && (half || rest);
            default: up = !big.s && (half || rest);
        endcase
    end

    // Normalisation.
    logic [6:0]  lead, left;
    logic [79:0] normal;
    always_comb begin
        lead = 7'd80;
        for (int i = 0; i < 80; i++) if (sum[i]) lead = 7'd79 - 7'(i);
        left = flow == W_ROUND && big.e < $signed({11'd0, lead}) ? big.e[6:0] : lead;
        normal = sum[79:0] << left;
    end

    // Multiplication: nine products of 27 bits, then their sum. ------------------------------
    (* multstyle = "dsp" *) logic [53:0] part [3][3];
    logic [161:0] product, total;
    always_ff @(posedge clk)
        for (int i = 0; i < 3; i++) for (int j = 0; j < 3; j++) part[i][j] <= limb(x.m, i) * limb(y.m, j);
    function automatic logic [53:0] limb(input logic [79:0] m, input int i);
        logic [80:0] v;
        v = {1'b0, m} >> (27 * i); limb = {27'd0, v[26:0]};
    endfunction
    always_comb begin
        total = {part[2][2], part[1][1], part[0][0]};
        total = total + ({27'd0, part[1][2], part[0][1], 27'd0} + {27'd0, part[2][1], part[1][0], 27'd0})
                      + ({54'd0, part[0][2], 54'd0} + {54'd0, part[2][0], 54'd0});
    end

    // Division, remainder and square root, two bits or one in a clock. ------------------------
    logic [82:0]  rem;
    logic [81:0]  quo, rad;
    logic [17:0]  cnt;
    logic [82:0]  r1, r2, d0, d1;
    logic [84:0]  rs0, ds;
    logic         b0, b1;
    logic         rooting;
    assign d0 = rem - {3'd0, y.m};
    assign b0 = !d0[82];
    assign r1 = (b0 ? d0 : rem) << 1;
    assign d1 = r1 - {3'd0, y.m};
    assign b1 = !d1[82];
    assign r2 = (b1 ? d1 : r1) << 1;
    assign rs0 = {rem, rad[81:80]};
    assign ds  = rs0 - {1'b0, quo, 2'b01};

    // Decimal digits.
    logic [67:0] bcd, bcd3;
    always_comb
        for (int i = 0; i < 17; i++) bcd3[4 * i +: 4] = bcd[4 * i +: 4] > 4'd4 ? bcd[4 * i +: 4] + 4'd3 : bcd[4 * i +: 4];
    wire [9:0] exp3 = {6'd0, mem[91:88]} * 10'd100 + {6'd0, mem[87:84]} * 10'd10 + {6'd0, mem[83:80]};

    // Ports of the register file. -----------------------------------------------------------
    assign ra = st == S_READ ? word.a : st == S_IDLE ? {2'd0, busy ? rs : reg_sel} : {2'd0, rs};
    assign rb = st == S_READ ? word.b[4:0] : {2'd0, rd};
    always_comb begin
        we = 1'b0; wa = uw.dst; wd = z;
        case (st)
            S_IDLE:  begin we = reg_we; wa = {2'd0, reg_sel}; wd = {reg_d[79], 3'd0, reg_d[78:64], reg_d[63:0], 16'd0}; end
            S_CLEAR: begin we = 1'b1; wa = {2'd0, cnt[2:0]}; wd = {1'b0, 18'h07FFF, {64{1'b1}}, 16'd0}; end
            S_SRC_W: begin we = 1'b1; wa = 5'd8; end
            S_DST_W: begin we = 1'b1; wa = 5'd9; end
            S_WRITE: we = 1'b1;
            S_DONE:  begin we = wr; wa = {2'd0, second ? rs2 : rd}; end
            default: ;
        endcase
    end
    logic [2:0] rs2;                     // FSINCOS: the register of the cosine
    logic [3:0] z_cc;
    assign z_cc = {z.s, z.m == 0 && z.e != 18'h07FFF, z.e == 18'h07FFF && z.m[78:0] == 0, z.e == 18'h07FFF && z.m[78:0] != 0};

    wire test_a_zero = !qa.m[79];
    wire signed [17:0] at_least = BIAS + $signed({{9{word.b[8]}}, word.b});
    logic taken;
    always_comb
        case (word.dst[3:0])
            4'd0:    taken = 1'b1;
            4'd1:    taken = qa.s;
            4'd2:    taken = !qa.s;
            4'd3:    taken = test_a_zero;
            4'd4:    taken = !test_a_zero;
            4'd5:    taken = !test_a_zero && qa.e >= at_least;
            4'd6:    taken = test_a_zero || qa.e < at_least;
            4'd7:    taken = n[{2'd0, word.b[3:0]}];
            default: taken = !n[{2'd0, word.b[3:0]}];
        endcase

    // A store's result. ---------------------------------------------------------------------
    logic [63:0] limit;                  // the largest integer
    logic        fits;
    always_comb begin
        limit = f == F_L ? 64'h7FFFFFFF : f == F_W ? 64'h7FFF : 64'h7F;
        fits = !n_big && $signed(n) <= $signed(limit) && $signed(n) >= $signed(~limit);
    end
    wire  is_int = f == F_L || f == F_W || f == F_B;
    function automatic logic [95:0] left_int(input logic [2:0] ff, input logic [31:0] v);
        left_int = ff == F_L ? {v, 64'd0} : ff == F_W ? {v[15:0], 80'd0} : {v[7:0], 88'd0};
    endfunction

    extended_t v;                        // a store's source
    assign v = exceptional;

    logic [16:0] scale;
    always_comb begin
        // The change of the exponent by FSCALE and 2^n, kept inside what the exponent holds.
        logic signed [63:0] by;
        by = uw.imm[0] ? $signed(n) : $signed(n) >>> 5;
        scale = by > 64'sd50000 ? 17'd50000 : by < -64'sd50000 ? -17'd50000 : by[16:0];
    end

    wire [63:0] sum_int = sum[65:2];
    wire cosine = micro && uw.op == O_STC;
    wire none = micro && uw.none, compare = micro && uw.compare && !cosine;
    wire [79:0] sgl_mask = word.op == O_MUL && word.sgl ? {{24{1'b1}}, 56'd0} : '1;   // FSGLMUL looks at 24 bits
    always_ff @(posedge clk) begin
        done <= 1'b0;
        case (st)
            S_IDLE: begin
                busy <= start;
                if (start) begin
                    op <= opmode; f <= fmt; rs <= kind == K_STORE ? dst : src; rd <= dst; rs2 <= opmode[2:0]; mem <= operand;
                    from_mem <= kind == K_MEM; store <= kind == K_STORE;
                    exc <= '0; set_cc <= 1'b0; set_quotient <= 1'b0; second <= 1'b0; pin <= 1'b0; inexact <= 1'b0; n_big <= 1'b0; micro <= 1'b0; over <= 1'b0;
                    rnd <= mode; to <= prec == 2'd3 ? 2'd2 : prec; wide <= 1'b0;
                    cnt <= 18'd7;
                    st <= kind == K_CLEAR ? S_CLEAR : kind == K_CONST ? S_KTAKE : S_SRC;
                end
            end
            S_CLEAR: begin cnt <= cnt - 18'd1; if (cnt == 0) begin st <= S_IDLE; busy <= 1'b0; done <= 1'b1; end end

            // FMOVECR.
            S_KTAKE: begin
                z <= known ? constant : '0; set_cc <= 1'b1; st <= S_ROUND;
            end

            // The source, then the destination, normalised, into S and D.
            S_SRC: begin
                x <= u; z <= u; src_z <= u_z; src_i <= u_i; src_n <= u_n; src_q <= u_q;
                exceptional <= {u.s, u.e[14:0], u.m[79:16]};
                flow <= W_ADD; big <= '{s: u.s, e: u.e, m: '0}; sum <= {1'b0, u.m}; ret <= S_SRC_W; zero_s <= u.s;
                st <= S_SRC_W;
                if (u_int) begin n <= u_n64; st <= S_SRC_N; end
                else if (!u.m[79] && !u_z && !u_i && !u_n) st <= S_NORM;
                if (u_dec) begin pin <= 1'b1; to <= 2'd0; end
                pc <= 9'h040;
            end
            S_SRC_N: begin                                      // an integer
                sum <= {1'b0, n[63] ? -n : n, 16'd0}; big <= '{s: n[63], e: BIAS + 18'sd63, m: '0}; zero_s <= 1'b0;
                src_z <= n == 0; st <= S_NORM;
            end
            S_SRC_W: begin
                x <= z; if (!store) exceptional <= {z.s, z.e[14:0], z.m[79:16]};
                st <= pin ? S_READ : store ? S_SPECIAL : S_DST;
            end
            S_DST: begin
                y <= u; z <= u; dst_z <= u_z; dst_i <= u_i; dst_n <= u_n; dst_q <= u_q;
                flow <= W_ADD; big <= '{s: u.s, e: u.e, m: '0}; sum <= {1'b0, u.m}; ret <= S_DST_W; zero_s <= u.s;
                st <= dyadic && !u.m[79] && !u_z && !u_i && !u_n ? S_NORM : S_DST_W;
            end
            S_DST_W: begin y <= z; st <= S_SPECIAL; pc <= {3'd0, op[5:0]}; end

            S_SPECIAL: begin
                n <= '0; to <= prec == 2'd3 ? 2'd2 : prec; micro <= 1'b0; src_s <= x.s; dst_s <= y.s;
                if (store) begin
                    st <= S_PACK;
                    pc <= is_int ? 9'h042 : 9'h041;
                    if (!src_n && !src_i && !src_z) begin
                        if (is_int) st <= S_JUMP;
                        else if (f == F_P || f == F_PD) begin
                            st <= S_JUMP; n <= {{57{kfactor[6]}}, kfactor};
                            exc[5] <= !kfactor[6] && kfactor > 7'd17;
                        end else if (f != F_X) begin to <= f == F_S ? 2'd1 : 2'd2; st <= S_ROUND; end
                    end
                    if (src_n && !src_q) exc[6] <= 1'b1;
                    if (is_int && (src_i || src_n)) exc[5] <= 1'b1;
                end else begin
                    set_cc <= 1'b1;
                    if (op == 7'h21 || op == 7'h25) begin set_quotient <= 1'b1; quotient <= {sd, 7'd0}; end
                    st <= S_READ;
                    if (cmp_special) begin
                        z <= '{s: cmp_equal ? y.s : dst_i ? y.s : !x.s, e: BIAS, m: cmp_equal ? '0 : {1'b1, 79'd0}};
                        wr <= 1'b0; st <= S_DONE;
                    end else if (sp) begin
                        exc[6] <= (src_n && !src_q) || (dyadic && dst_n && !dst_q);
                        exc[5] <= sp_operr; exc[2] <= sp_dz;
                        st <= S_KWAIT;
                    end
                end
            end
            // The special result; its constant takes a clock.
            S_KWAIT: begin
                case (sp_v)
                    V_NAN:   z <= '{s: 1'b0, e: 18'h07FFF, m: {{64{1'b1}}, 16'd0}};
                    V_S:     z <= '{s: src_n ? x.s : sp_s, e: x.e, m: x.m | {1'b0, src_n, 78'd0}};
                    V_D:     z <= '{s: y.s, e: y.e, m: y.m | {1'b0, dst_n, 78'd0}};
                    V_INF:   z <= '{s: sp_s, e: 18'h07FFF, m: '0};
                    V_ZERO:  z <= '{s: sp_s, e: '0, m: '0};
                    default: z <= {sp_s, constant[97:0]};
                endcase
                st <= S_RESULT;
            end
            S_RESULT: begin
                if (z.m == 0 && z.e != 18'h07FFF) z.e <= '0;
                wr <= !(op == 7'h3A || op == 7'h38);
                st <= S_DONE;
                if ((exc[6] && en_snan) || (exc[5] && en_operr) || (exc[2] && en_dz)) wr <= 1'b0;
                else if (op[6:3] == 4'b0110) begin              // FSINCOS: the cosine is one or the same NaN
                    if (!second) begin second <= 1'b1; other <= z; if (src_z) z <= '{s: 1'b0, e: BIAS, m: {1'b1, 79'd0}}; end
                end
                if (z.e != 18'h07FFF && z.m != 0) st <= S_ROUND;
            end

            // Microinstructions. ----------------------------------------------------------------
            S_READ: begin
                uw <= word; micro <= 1'b1; pc <= pc + 9'd1; st <= word.b[8] ? S_CONST : S_EXEC;
                x <= '{s: word.sa == 2'd2 ? 1'b0 : qa.s ^ word.sa[0], e: qa.e, m: qa.m & sgl_mask};
                y <= '{s: qb.s ^ word.sb, e: qb.e, m: qb.m & sgl_mask};
                case (word.op)
                    O_BR:   begin if (taken) pc <= word.imm; st <= S_JUMP; end
                    O_CALL: begin link1 <= link0; link0 <= pc + 9'd1; pc <= word.imm; st <= S_JUMP; end
                    O_RET:  begin link0 <= link1; pc <= link0; st <= S_JUMP; end
                    default: ;
                endcase
            end
            S_CONST: begin y <= {constant[98] ^ uw.sb, constant[97:0]}; st <= S_EXEC; end
            S_EXEC: begin
                ret <= S_WRITE; flow <= W_ADD; st <= S_WRITE; z <= x; zero_s <= x.s;
                case (uw.op)
                    O_ADD: begin
                        big <= y_big ? y : x; low <= y_big ? x.m : y.m; sub <= x.s ^ y.s;
                        gap <= far(y_big ? -e_diff : e_diff); if (x_none || y_none) gap <= 7'd100;
                        zero_s <= x_none && y_none && x.s == y.s ? x.s : uw.last && mode == 2'd2;
                        st <= S_SHIFT;
                    end
                    O_MUL:  st <= S_MUL2;
                    O_DIV, O_MOD, O_SQRT: begin
                        rem <= {3'd0, x.m}; quo <= '0; cnt <= 18'd82; rooting <= uw.op == O_SQRT; st <= S_STEP;
                        big <= '{s: x.s ^ y.s, e: x.e - y.e + BIAS - 18'sd1, m: '0};
                        if (uw.op == O_MOD) begin
                            big <= '{s: 1'b0, e: y.e, m: '0}; cnt <= x.e - y.e + 18'd1; zero_s <= 1'b0;
                            if (x.e < y.e || x_none) begin n <= '0; st <= S_WRITE; end
                        end else if (uw.op == O_SQRT) begin
                            rem <= '0; cnt <= 18'd81; rad <= x.e[0] ? {1'b0, x.m, 1'b0} : {x.m, 2'd0};
                            big <= '{s: 1'b0, e: ((x.e - BIAS) >>> 1) + BIAS, m: '0};
                            if (x_none) st <= S_WRITE;
                        end else if (x_none) begin z.s <= x.s ^ y.s; st <= S_WRITE; end
                        else if (y_none) begin z <= '{s: x.s, e: BIAS + 18'sd20000, m: {1'b1, 79'd0}}; st <= S_WRITE; end
                    end
                    O_INT: begin
                        big <= '{s: x.s, e: BIAS + 18'sd77, m: '0}; low <= x.m;
                        rnd <= uw.imm[1:0] == 2'd0 ? 2'd0 : uw.imm[1:0] == 2'd1 ? 2'd1 : mode;
                        gap <= x_none ? 7'd100 : far({1'b0, BIAS + 18'sd77} - {x.e[17], x.e}); flow <= W_INT; st <= S_SHIFT;
                        n_big <= 1'b0;
                        if (!x_none && x.e >= BIAS + 18'sd62) begin
                            n <= x.s ? -(64'd1 << 40) : 64'd1 << 40; n_big <= 1'b1;
                            if (x.e > BIAS + 18'sd77) st <= S_WRITE;
                        end
                    end
                    O_MOV, O_STC: ;
                    O_XS:   z.s <= x.s ^ y.s;
                    O_SCI:  z.e <= x.e + {{9{uw.imm[8]}}, uw.imm};
                    O_SCN:  z.e <= x.e + {scale[16], scale};
                    O_EXPO: begin n <= {{46{x.e[17]}}, x.e} - 64'd16383; st <= S_READ; end
                    O_NTOF: begin
                        sum <= {1'b0, n[63] ? -n : n, 16'd0}; big <= '{s: n[63], e: BIAS + 18'sd63, m: '0}; zero_s <= 1'b0; st <= S_NORM;
                    end
                    O_MANT: z.e <= BIAS;
                    O_NADD: begin n <= n + {{55{uw.imm[8]}}, uw.imm}; st <= S_READ; end
                    O_BCDI: begin
                        n <= (mem[94] ? -{54'd0, exp3} : {54'd0, exp3}) - 64'd16; st <= S_READ;
                        if (!uw.imm[0]) begin n <= '0; bcd <= mem[67:0]; cnt <= 18'd17; st <= S_DIGITS; end
                    end
                    O_BCDO: begin quo <= {n[56:0], 25'd0}; bcd <= '0; cnt <= 18'd57; st <= S_DIGITS; end
                    default: z <= y;                            // O_LDC
                endcase
            end
            S_JUMP: st <= S_READ;
            S_WRITE: begin
                st <= uw.op == O_STC || uw.last ? S_ROUND : S_READ;
                if (uw.last && uw.sgl) begin to <= 2'd1; wide <= 1'b1; end
            end

            S_SHIFT: begin low <= shift_right(low, gap); st <= S_ADD; end
            S_ADD: begin
                st <= S_NORM;
                if (flow == W_ADD) sum <= sub ? {1'b0, big.m} - {1'b0, low} : {1'b0, big.m} + {1'b0, low};
                else begin
                    sum <= {1'b0, low & keep} + (up ? step : 81'd0);
                    if (flow == W_ROUND || uw.imm[2]) inexact <= inexact | half | rest;
                    if (flow == W_ROUND) st <= S_ROUND2;
                end
            end
            S_NORM: begin
                z <= '{s: big.s, e: big.e - {11'd0, left}, m: normal};
                if (sum[80]) z <= '{s: big.s, e: big.e + 18'sd1, m: {sum[80:2], |sum[1:0]}};
                if (sum == 0) z <= '{s: zero_s, e: '0, m: '0};
                if (flow == W_INT && !n_big) n <= big.s ? -sum_int : sum_int;
                st <= ret;
            end

            S_MUL2: begin product <= total; st <= S_MUL3; end
            S_MUL3: begin
                z.s <= x.s ^ y.s; st <= S_WRITE;
                if (product[159]) begin z.m <= {product[159:81], |product[80:0]}; z.e <= x.e + y.e - BIAS + 18'sd1; end
                else begin z.m <= {product[158:80], |product[79:0]}; z.e <= x.e + y.e - BIAS; end
                if (x_none || y_none) begin z.m <= '0; z.e <= '0; end
            end

            S_STEP: begin
                if (rooting) begin
                    rem <= ds[84] ? rs0[82:0] : ds[82:0]; quo <= {quo[80:0], !ds[84]}; rad <= rad << 2; cnt <= cnt - 18'd1;
                    if (cnt == 0) begin rem <= rem; quo <= quo; sum <= {1'b0, quo[80:2], quo[1] | quo[0] | (rem != 0)}; st <= S_NORM; end
                end else if (cnt == 0) begin
                    sum <= {quo[81:2], quo[1] | quo[0] | (rem != 0)}; st <= S_NORM;
                    if (uw.op == O_MOD) begin sum <= rem[81:1]; n <= quo[63:0]; end
                end else if (cnt[0]) begin rem <= r1; quo <= {quo[80:0], b0}; cnt <= cnt - 18'd1; end
                else begin rem <= r2; quo <= {quo[79:0], b0, b1}; cnt <= cnt - 18'd2; end
            end

            S_DIGITS: begin
                cnt <= cnt - 18'd1;
                if (uw.op == O_BCDI) begin
                    n <= (n << 3) + (n << 1) + {60'd0, bcd[67:64]}; bcd <= bcd << 4;
                    if (cnt == 18'd1) st <= S_READ;
                end else begin
                    {bcd, quo} <= {bcd3[66:0], quo, 1'b0};
                    if (cnt == 0) begin
                        bcd <= bcd; st <= S_READ;
                        if (!uw.imm[0]) digits <= bcd;
                        else begin exp_digits <= bcd[15:0]; exp_s <= x.s && !x_none; st <= S_PACK; end
                    end
                end
            end

            // Rounding of z into a register, or into the format of a store. ------------------------
            S_ROUND: begin
                big <= '{s: z.s, e: tiny ? e_min : z.e, m: '0}; low <= {z.m[79:1], z.m[0] | (micro && (uw.jam || cosine))};
                gap <= tiny ? far({e_min[17], e_min} - {z.e[17], z.e}) : 7'd0; was_tiny <= tiny;
                flow <= W_ROUND; rnd <= mode; st <= S_SHIFT;
                if (none || compare || z.m == 0) begin
                    wr <= !compare; second <= cosine; st <= store ? S_PACK : S_DONE; sum <= '0;
                    if (z.m == 0) begin z.e <= '0; if (compare) z.s <= dst_s; end
                    if (pin) begin pin <= 1'b0; st <= S_SRC_W; end
                    else if (inexact && !store) exc[1] <= 1'b1;
                end
            end
            S_ROUND2: begin                                     // the exponent is known here, but for a carry
                z <= '{s: big.s, e: big.e - {11'd0, left}, m: normal};
                if (sum[80]) z <= '{s: big.s, e: big.e + 18'sd1, m: {sum[80:1]}};
                if (sum == 0) z <= '{s: big.s, e: '0, m: '0};
                if (was_tiny) begin
                    exc[3] <= 1'b1; exceptional <= {big.s, z.e[14:0], z.m[79:16]};
                end
                wr <= 1'b1; second <= cosine;
                if (sum[80] ? big.e >= e_max : big.e > e_max) begin
                    exc[4] <= 1'b1; over <= 1'b1; exceptional <= {big.s, z.e[14:0], z.m[79:16]};
                    if (rnd == 2'd0 || rnd == {1'b1, !big.s}) z <= '{s: big.s, e: 18'h07FFF, m: '0};
                    else z <= '{s: big.s, e: e_max, m: keep};
                end
                if (inexact) begin if (pin) exc[0] <= 1'b1; else exc[1] <= 1'b1; end
                st <= store ? S_PACK : S_DONE;
                if (pin) begin pin <= 1'b0; inexact <= 1'b0; st <= S_SRC_W; end
            end

            S_PACK: begin
                st <= S_IDLE; busy <= 1'b0; done <= 1'b1;
                case (f)
                    F_L, F_W, F_B: begin
                        result <= left_int(f, n[31:0]);
                        if (src_n) result <= f == F_L ? {v.m[63], 1'b1, v.m[61:32], 64'd0} : f == F_W ? {v.m[63], 1'b1, v.m[61:48], 80'd0} : {v.m[63], 1'b1, v.m[61:56], 88'd0};
                        else if (src_z) result <= '0;
                        else if (src_i || !fits) begin exc[5] <= 1'b1; result <= left_int(f, v.s ? ~limit[31:0] : limit[31:0]); end
                        else if (inexact) exc[1] <= 1'b1;
                    end
                    F_S: begin
                        result <= {z.s, z.m[79] ? z.e[7:0] - 8'h80 : 8'd0, z.m[78:56], 64'd0};
                        if (over && z.e == 18'h07FFF) result <= {z.s, 8'hFF, 23'd0, 64'd0};
                        else if (z.m != 0 && z.e < 18'sh03F81) result <= {z.s, 8'd0, sum[78:56], 64'd0};
                        if (src_z) result <= {v.s, 95'd0};
                        if (src_i || src_n) result <= {v.s, 8'hFF, v.m[62] | src_n, v.m[61:40], 64'd0};
                    end
                    F_D: begin
                        result <= {z.s, z.m[79] ? z.e[10:0] - 11'h400 : 11'd0, z.m[78:27], 32'd0};
                        if (over && z.e == 18'h07FFF) result <= {z.s, 11'h7FF, 52'd0, 32'd0};
                        else if (z.m != 0 && z.e < 18'sh03C01) result <= {z.s, 11'd0, sum[78:27], 32'd0};
                        if (src_z) result <= {v.s, 95'd0};
                        if (src_i || src_n) result <= {v.s, 11'h7FF, v.m[62] | src_n, v.m[61:11], 32'd0};
                    end
                    F_X: result <= {v.s, v.e, 16'd0, v.m[63], v.m[62] | src_n, v.m[61:0]};
                    default: begin
                        result <= {v.s, exp_s, 2'b00, exp_digits[11:0], exp_digits[15:12], 8'd0, digits};
                        result[95] <= v.s;
                        if (micro && exp_digits[15:12] != 0) exc[5] <= 1'b1;
                        if (inexact) exc[1] <= 1'b1;
                        if (src_z) result <= {v.s, 95'd0};
                        if (src_i || src_n) result <= {v.s, 15'h7FFF, 16'd0, src_n && v.m[63], v.m[62] | src_n, v.m[61:0]};
                    end
                endcase
            end

            default: begin                                      // S_DONE: the register is written now
                cc <= z_cc;
                if (second && micro) begin second <= 1'b0; st <= S_READ; end
                else if (second) begin second <= 1'b0; z <= other; end
                else begin
                    st <= S_IDLE; busy <= 1'b0; done <= 1'b1;
                    if (micro && uw.quot) quotient <= {src_s ^ dst_s, n[6:0]};
                end
            end
        endcase
        if (rst) begin st <= S_IDLE; busy <= 1'b0; done <= 1'b0; end
    end
endmodule

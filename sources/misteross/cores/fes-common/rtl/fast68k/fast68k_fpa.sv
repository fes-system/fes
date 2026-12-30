// SPDX-License-Identifier: GPL-3.0-or-later
// Floating-point arithmetic of the fast 680x0: one pipeline of ten stages that adds, multiplies, rounds and converts, and
// a divider and square root beside it, which use the pipeline's second half to normalise and round.
//   1 compare   2 swap   3, 4 align   5 add   6 count zeros   7 normalise   8, 9 round   10 range and flags
// Multiplication has its product after stage 5. An operation may start in every clock in which `ready` is high; division and
// square root also want `ready_div`. A result that turns out to be denormal goes through a second time with the right shift, and
// a third time to be normalised if it is for a register. So results can come out of order: `tag` says whose they are.
//
// A number has a sign, class bits, a biased exponent of 18 bits and 64 bits of significand with the top bit set, also for
// what is denormal in memory.
package fast68k_fpa_pkg;
    typedef struct packed {logic s, z, i, n; logic signed [17:0] e; logic [63:0] m;} fnum_t;      // zero, infinity, NaN
    typedef enum logic [2:0] {P_ADD, P_MUL, P_PASS, P_DIV, P_SQRT, P_INT, P_CMP} fop_t;            // b is the source; ADD and CMP: a + b
endpackage

module fast68k_fpa import fast68k_fpa_pkg::*; #(parameter int TAG = 8) (
    input  logic        clk, rst,
    input  logic        start, input fop_t op,
    input  logic [1:0]  prec, mode,                                  // 0 extended, 1 single, 2 double; nearest, zero, down, up
    input  logic        wide,                                        // rounds to prec, but in the extended range; extended itself then has no lower limit
    input  logic [1:0]  isz,                                         // P_INT: 0 byte, 1 word, 2 long
    input  fnum_t       a, b,
    input  logic        keep,                                        // a denormal result stays unnormalised, at the lowest exponent
    input  logic [TAG-1:0] tag,
    output logic        ready, ready_div,
    output logic        done, output fnum_t r,                       // P_INT: the integer is in the low half of r.m
    output logic [TAG-1:0] r_tag,
    output logic        snan, operr, ovfl, unfl, dz, inex
);
    localparam logic signed [17:0] BIAS = 18'sd16383, NIL = -18'sd100000;
    function automatic logic signed [17:0] lowest(input logic [1:0] p, input logic w); lowest = p == 0 ? (w ? NIL : 18'sd0) : w ? 18'sd0 : p == 2'd1 ? 18'sh3F81 : 18'sh3C01; endfunction
    function automatic logic signed [17:0] highest(input logic [1:0] p, input logic w); highest = w || p == 0 ? 18'sh7FFE : p == 2'd1 ? 18'sh407E : 18'sh43FE; endfunction
    typedef struct packed {
        logic v, sp, again, fix, keep, un, ix; fop_t op; logic [1:0] prec, mode, isz; logic wide, s;             // sp: the result is known; fix: do not normalise
        logic snan, operr, dz; logic [TAG-1:0] tag; logic signed [17:0] e;         // un, ix: found by an earlier pass
    } ctl_t;

    // What needs no arithmetic, and what is wrong with the operands. ---------------------------------
    fnum_t q; logic sp, q_snan, q_operr, q_dz; logic dy, ps;
    always_comb begin
        dy = op inside {P_ADD, P_MUL, P_DIV, P_CMP}; ps = a.s ^ b.s;
        sp = 1'b1; q = b; q_snan = 1'b0; q_operr = 1'b0; q_dz = 1'b0;
        if (b.n || (dy && a.n)) begin
            q = dy && a.n ? a : b; q.m[62] = 1'b1; q_snan = (b.n && !b.m[62]) || (dy && a.n && !a.m[62]); q_operr = op == P_INT;
        end else case (op)
            P_ADD, P_CMP:
                if (a.i && b.i) begin q = a; if (a.s != b.s) begin if (op == P_CMP) begin q.i = 1'b0; q.z = 1'b1; end else q_operr = 1'b1; end end
                else if (a.i) q = a; else if (b.i) q = b;
                else if (a.z && b.z) begin q = a; q.s = a.s == b.s || op == P_CMP ? a.s : mode == 2'd2; end
                else sp = 1'b0;
            P_MUL: if ((a.i && b.z) || (a.z && b.i)) q_operr = 1'b1;
                else if (a.i || b.i || a.z || b.z) begin q = a.i || a.z ? a : b; q.s = ps; end else sp = 1'b0;
            P_DIV: if ((a.i && b.i) || (a.z && b.z)) q_operr = 1'b1;
                else if (a.i || a.z) begin q = a; q.s = ps; end
                else if (b.i) begin q = '0; q.z = 1'b1; q.s = ps; end
                else if (b.z) begin q = '0; q.i = 1'b1; q.s = ps; q_dz = 1'b1; end else sp = 1'b0;
            P_SQRT: if (b.z) q = b; else if (b.s) q_operr = 1'b1; else if (!b.i) sp = 1'b0;
            P_INT: if (b.i) begin q_operr = 1'b1; q.n = 1'b0; end else if (!b.z) sp = 1'b0;
            default: if (!b.i && !b.z) sp = 1'b0;
        endcase
        if (q_operr && op != P_INT) begin q = '0; q.n = 1'b1; q.m = '1; end
        if (q.z || q.i) q.m = '0;
        if (op == P_INT && sp) begin                                 // the integer itself
            if (b.n) q.m = isz == 2'd0 ? 64'({b.m[63], 1'b1, b.m[61:56]}) : isz == 2'd1 ? 64'({b.m[63], 1'b1, b.m[61:48]}) : 64'({b.m[63], 1'b1, b.m[61:32]});
            else if (b.i) q.m = 64'((isz == 2'd0 ? 32'h7F : isz == 2'd1 ? 32'h7FFF : 32'h7FFFFFFF) + 32'(b.s));
        end
    end
    wire to_div = (op == P_DIV || op == P_SQRT) && !sp;

    // Stage 1. A second pass takes the unrounded result with its shift. ---------------------------
    ctl_t c1, c2, c3, c4, c5, c6, c7, c8, c9; fnum_t q1, q2, q3, q4, q5, q6, q7, q8, q9;
    logic [66:0] a1, b1; logic signed [17:0] ae1, be1; logic a_less, as1, bs1; logic [6:0] amt1; logic given1;
    logic norm; ctl_t nc; logic redo; ctl_t rc; logic [66:0] rm; logic [17:0] ramt;
    wire signed [17:0] to_int = BIAS + 18'sd63 - b.e;                // right by this and the unit is at bit 0
    always_ff @(posedge clk) begin
        c1 <= '{v: start && !to_div, sp: sp, again: 1'b0, fix: op == P_INT, keep: keep, un: 1'b0, ix: 1'b0, op: op, prec: op inside {P_CMP, P_INT} ? 2'd0 : prec, mode: op == P_CMP ? 2'd0 : mode, isz: isz, wide: wide,
            s: 1'b0, snan: q_snan, operr: q_operr, dz: q_dz, tag: tag, e: '0};
        q1 <= q; a1 <= {a.m, 3'd0}; b1 <= {b.m, 3'd0}; ae1 <= a.z ? NIL : a.e; be1 <= b.z ? NIL : b.e; as1 <= a.s; bs1 <= b.s; given1 <= 1'b0;
        amt1 <= to_int < 0 ? 7'd0 : to_int > 18'sd127 ? 7'd127 : to_int[6:0];
        if (op == P_INT && to_int < 18'sd1) c1.operr <= !sp || q_operr;  // 64 bits before the point: too much for any
        if (op == P_PASS || op == P_INT) begin a1 <= '0; ae1 <= NIL; as1 <= b.s; given1 <= op == P_INT; end
        if (redo) begin c1 <= rc; b1 <= rm; a1 <= '0; as1 <= rc.s; bs1 <= rc.s; given1 <= 1'b1; amt1 <= ramt > 18'd127 ? 7'd127 : ramt[6:0]; end
        if (norm) begin c1 <= nc; given1 <= 1'b0; b1 <= {r.m, 3'd0}; be1 <= r.e; a1 <= '0; ae1 <= NIL; as1 <= r.s; bs1 <= r.s; end
        if (rst) c1.v <= 1'b0;
    end
    assign a_less = {ae1 < be1} || (ae1 == be1 && a1 < b1);
    // Stage 2
    logic [66:0] big2, small2; logic [6:0] amt2; logic sub2; logic signed [17:0] d_ab, d_ba;
    assign d_ab = ae1 - be1; assign d_ba = be1 - ae1;
    always_ff @(posedge clk) begin
        c2 <= c1; q2 <= q1; sub2 <= as1 ^ bs1;
        if (given1) begin big2 <= '0; small2 <= b1; amt2 <= amt1; c2.s <= bs1; if (!c1.again) c2.e <= '0; end
        else if (a_less) begin big2 <= b1; small2 <= a1; amt2 <= |d_ba[17:7] ? 7'd127 : d_ba[6:0]; c2.s <= bs1; c2.e <= be1; end
        else begin big2 <= a1; small2 <= b1; amt2 <= |d_ab[17:7] ? 7'd127 : d_ab[6:0]; c2.s <= as1; c2.e <= ae1; end
        if (rst) c2.v <= 1'b0;
    end
    // Stages 3 and 4: right by 16s, then by the rest. What falls off stays as the lowest bit.
    logic [66:0] big3, small3, big4, small4; logic [3:0] amt3; logic sub3, sub4;
    always_ff @(posedge clk) begin
        c3 <= c2; q3 <= q2; big3 <= big2; sub3 <= sub2; amt3 <= amt2[3:0];
        case (amt2[6:4])
            3'd0: small3 <= small2; 3'd1: small3 <= {16'd0, small2[66:17], |small2[16:0]}; 3'd2: small3 <= {32'd0, small2[66:33], |small2[32:0]};
            3'd3: small3 <= {48'd0, small2[66:49], |small2[48:0]}; 3'd4: small3 <= {64'd0, small2[66:65], |small2[64:0]}; default: small3 <= {66'd0, |small2};
        endcase
        c4 <= c3; q4 <= q3; big4 <= big3; sub4 <= sub3;
        begin logic [81:0] w; w = {small3, 15'd0} >> amt3; small4 <= {w[81:16], |w[15:0]}; end
        if (rst) begin c3.v <= 1'b0; c4.v <= 1'b0; end
    end
    // The product: operands in stage 1, then the multiplier's own registers.
    logic [63:0] ma, mb; logic [127:0] p2, p3, p4; logic signed [17:0] me1, me2, me3, me4; logic ms1, ms2, ms3, ms4;
    always_ff @(posedge clk) begin
        ma <= {a.m[63:40], wide ? 40'd0 : a.m[39:0]}; mb <= {b.m[63:40], wide ? 40'd0 : b.m[39:0]};         // FSGLMUL takes 24 bits of each
        p2 <= ma * mb; p3 <= p2; p4 <= p3;
        me1 <= a.e + b.e - BIAS + 18'sd1; ms1 <= ps; me2 <= me1; ms2 <= ms1; me3 <= me2; ms3 <= ms2; me4 <= me3; ms4 <= ms3;
    end
    // Stage 5: 68 bits, the top one for a carry. The lowest bit is sticky.
    logic [67:0] m5; logic run, fin; logic [66:0] dv_m; logic signed [17:0] se; ctl_t sc;
    logic twice; wire dv_go = fin && !c4.v && !twice;
    always_ff @(posedge clk) begin
        c5 <= c4; q5 <= q4; c5.e <= c4.e + 18'sd1;
        m5 <= sub4 ? {1'b0, big4} - {1'b0, small4} : {1'b0, big4} + {1'b0, small4};
        if (c4.op == P_MUL && !c4.again) begin m5 <= {p4[127:61], |p4[60:0]}; c5.e <= me4; c5.s <= ms4; end
        if (dv_go) begin c5 <= sc; c5.e <= se; m5 <= {dv_m, 1'b0}; end
        if (rst) c5.v <= 1'b0;
    end
    // Stages 6 and 7
    logic [67:0] m6, m7; logic [6:0] lz5, lz6; logic none7;
    always_comb begin lz5 = 7'd68; for (int i = 0; i < 68; i++) if (m5[i]) lz5 = 7'(67 - i); end
    always_ff @(posedge clk) begin
        c6 <= c5; q6 <= q5; m6 <= m5; lz6 <= c5.fix ? 7'd1 : lz5;    // after a second pass the significand stays where it is
        c7 <= c6; q7 <= q6; m7 <= m6 << lz6; c7.e <= c6.e - 18'(lz6); none7 <= m6 == 0;
        if (rst) begin c6.v <= 1'b0; c7.v <= 1'b0; end
    end
    // Stage 8: tiny results leave the pipeline here once and come back shifted. The integer or significand is m7[67:4].
    logic tiny, tiny8, none8, up8, any8; logic [63:0] m8, unit8; logic g, t, l;
    assign tiny = !c7.sp && !c7.fix && !none7 && c7.op != P_CMP && c7.e < lowest(c7.prec, c7.wide);
    always_comb case (c7.fix && c7.op == P_INT ? 2'd0 : c7.prec)
        2'd1:    begin l = m7[44]; g = m7[43]; t = |m7[42:0]; end
        2'd2:    begin l = m7[15]; g = m7[14]; t = |m7[13:0]; end
        default: begin l = m7[4]; g = m7[3]; t = |m7[2:0]; end
    endcase
    always_ff @(posedge clk) begin
        c8 <= c7; q8 <= q7; c8.v <= c7.v && !(tiny && !c7.again); tiny8 <= c7.again; none8 <= none7; any8 <= g || t;
        redo <= c7.v && tiny && !c7.again; rc <= c7; rc.again <= 1'b1; rc.fix <= 1'b1; rc.e <= lowest(c7.prec, c7.wide); rm <= {m7[67:2], |m7[1:0]};
        ramt <= lowest(c7.prec, c7.wide) - c7.e;
        up8 <= c7.mode == 2'd0 ? g && (t || l) : (g || t) && c7.mode == (c7.s ? 2'd2 : 2'd3);
        m8 <= c7.prec == 2'd1 ? {m7[67:44], 40'd0} : c7.prec == 2'd2 ? {m7[67:15], 11'd0} : m7[67:4];
        unit8 <= c7.prec == 2'd1 ? 64'd1 << 40 : c7.prec == 2'd2 ? 64'd1 << 11 : 64'd1;
        if (rst) begin c8.v <= 1'b0; redo <= 1'b0; end
    end
    // Stage 9
    logic [64:0] m9; logic any9, tiny9, none9;
    always_ff @(posedge clk) begin
        c9 <= c8; q9 <= q8; m9 <= {1'b0, m8} + (up8 ? {1'b0, unit8} : 65'd0); any9 <= any8; tiny9 <= tiny8; none9 <= none8;
        if (rst) c9.v <= 1'b0;
    end
    // Stage 10
    logic signed [17:0] e9; logic over, to_inf, bad_int; logic [63:0] neg; logic [31:0] limit;
    assign e9 = c9.e + 18'(m9[64]);
    assign over = e9 > highest(c9.prec, c9.wide); assign to_inf = c9.mode == 2'd0 || c9.mode == (c9.s ? 2'd2 : 2'd3);
    assign limit = c9.isz == 2'd0 ? 32'h80 : c9.isz == 2'd1 ? 32'h8000 : 32'h80000000;
    assign bad_int = c9.operr || m9[64:32] != 0 || (c9.s ? m9[31:0] > limit : m9[31:0] >= limit);
    assign neg = 64'(32'(c9.s ? -m9[31:0] : m9[31:0]));
    always_ff @(posedge clk) begin
        done <= c9.v; r <= q9; r_tag <= c9.tag; norm <= 1'b0; nc <= c9;
        snan <= c9.snan; operr <= c9.operr; dz <= c9.dz; ovfl <= 1'b0; unfl <= c9.un; inex <= c9.ix;
        if (!c9.sp) begin
            r <= '{s: c9.s, z: 1'b0, i: 1'b0, n: 1'b0, e: e9, m: m9[64] ? {1'b1, 63'd0} : m9[63:0]};
            if (c9.op == P_INT) begin
                operr <= bad_int; inex <= any9 && !bad_int; r.m <= bad_int ? 64'(limit - 32'(!c9.s)) : neg;
            end else if (none9 && !tiny9) begin r.z <= 1'b1; r.m <= '0; r.s <= c9.op == P_CMP ? c9.s : c9.mode == 2'd2; end   // the difference of two equal numbers
            else begin
                inex <= c9.op != P_CMP && (any9 || c9.ix); unfl <= tiny9 || c9.un;
                if (tiny9 && m9 == 0) r.z <= 1'b1;
                else if (tiny9 && !m9[63] && !m9[64] && !c9.keep) begin              // for a register: once more, only to normalise it
                    done <= 1'b0; norm <= c9.v; nc.again <= 1'b0; nc.fix <= 1'b0; nc.op <= P_PASS; nc.prec <= 2'd0; nc.wide <= 1'b1; nc.un <= 1'b1; nc.ix <= any9;
                end
                if (over) begin
                    ovfl <= c9.op != P_CMP; inex <= c9.op != P_CMP && any9;
                    if (to_inf) begin r.i <= 1'b1; r.m <= '0; end
                    else begin r.e <= highest(c9.prec, c9.wide); r.m <= c9.prec == 2'd1 ? {24'hFFFFFF, 40'd0} : c9.prec == 2'd2 ? {{53{1'b1}}, 11'd0} : '1; end
                end
            end
        end
        if (rst) begin done <= 1'b0; norm <= 1'b0; end
    end

    // Division and square root: a bit a clock. -----------------------------------------------------
    // rem stays below the divisor, or below twice the root; 67 bits of quotient and a sticky one.
    logic [68:0] rem, dvr; logic [66:0] quo, bitat; logic [127:0] rad; logic [6:0] left; logic root;
    logic [69:0] trial, take; logic odd;
    assign odd = !b.e[0];                                            // the bias is odd
    always_comb begin
        take = root ? {1'b0, quo, 2'b01} : {1'b0, dvr};
        trial = root ? {rem[67:0], rad[127:126]} : {1'b0, rem};
    end
    wire fits = trial >= take; wire [69:0] less = trial - take;
    always_ff @(posedge clk) begin
        if (dv_go) fin <= 1'b0;
        if (start && to_div) begin
            run <= 1'b1; root <= op == P_SQRT; left <= 7'd67; quo <= '0; rem <= op == P_SQRT ? '0 : {5'd0, a.m}; dvr <= {5'd0, b.m};
            rad <= odd ? {b.m, 64'd0} : {1'b0, b.m, 63'd0};
            se <= op == P_SQRT ? 18'((19'(b.e) + 19'(BIAS)) >>> 1) : a.e - b.e + BIAS;
            sc <= '{v: 1'b1, sp: 1'b0, again: 1'b0, fix: 1'b0, op: op, prec: prec, mode: mode, isz: isz, wide: wide, s: op == P_DIV && ps, snan: 1'b0, operr: 1'b0, dz: 1'b0, keep: keep, un: 1'b0, ix: 1'b0, tag: tag, e: '0};
        end else if (run) begin
            left <= left - 7'd1; quo <= {quo[65:0], fits}; rad <= rad << 2;
            rem <= root ? (fits ? less[68:0] : trial[68:0]) : fits ? {less[67:0], 1'b0} : {rem[67:0], 1'b0};
            if (left == 7'd1) begin run <= 1'b0; fin <= 1'b1; end
        end
        if (rst) begin run <= 1'b0; fin <= 1'b0; end
    end
    assign dv_m = {quo[66:1], quo[0] || rem != 0};                   // the remainder has settled since the last bit, or is about to
    // Nobody starts while something goes through again, so two of those never want stage 1 at once.
    assign twice = redo || norm || (c1.v && c1.again) || (c2.v && c2.again) || (c3.v && c3.again) || (c4.v && c4.again) || (c5.v && c5.again) || (c6.v && c6.again)
        || (c7.v && c7.again) || (c8.v && c8.again) || (c9.v && c9.again);
    assign ready = !twice && !fin;
    assign ready_div = !run && !fin;
endmodule

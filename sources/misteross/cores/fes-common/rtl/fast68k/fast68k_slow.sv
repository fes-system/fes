// SPDX-License-Identifier: GPL-3.0-or-later
// What takes more than a clock: multiply, divide, extended and decimal arithmetic, rotates through X, bit fields, bounds.
// start is high in the first clock with the operands; done with the result. EX waits in between.
// b is the destination operand. The latch keeps a third operand, which an earlier micro-operation has put there.
module fast68k_slow import fast68k_pkg::*; (
    input  logic clk, rst, start, input alu_t op, input logic [1:0] sz, input logic [31:0] a, b, imm, input logic xi, zi,
    output logic done, output logic [31:0] res, output logic n, z, v, c, xo, trap
);
    logic [31:0] pa, pb, lat, k, r; logic [1:0] ps; alu_t po; logic [7:0] t; logic px, pz, live, nov;
    logic zs, zov, zval;                                             // Z only ever cleared; Z known already
    wire [31:0] rz = ps == 2'd0 ? {24'd0, r[7:0]} : ps == 2'd1 ? {16'd0, r[15:0]} : r;
    logic signed [32:0] ma, mb; logic signed [65:0] p1; logic [31:0] ph; logic hz, h1, lz;
    logic product, vr;
    assign res = product ? p1[31:0] : r;
    assign v = product ? (po == A_MULL ? !hz : po == A_MULLS && !(p1[31] ? h1 : hz)) : vr;
    assign z = product ? lz && (hz || po inside {A_MULU, A_MULS, A_MULL, A_MULLS}) : zov ? zval : rz == 0 && (!zs || pz);
    assign n = product ? (po inside {A_MULQ, A_MULQS} ? p1[63] : p1[31]) : zov && po != A_CMP2 ? nov : ps == 2'd0 ? r[7] : ps == 2'd1 ? r[15] : r[31];
    function automatic logic top(input logic [31:0] i, input logic [1:0] s); top = s == 2'd0 ? i[7] : s == 2'd1 ? i[15] : i[31]; endfunction
    function automatic logic [31:0] high(input logic [31:0] i, input logic [1:0] s); high = s == 2'd0 ? {i[7:0], 24'd0} : s == 2'd1 ? {i[15:0], 16'd0} : i; endfunction

    // Multiply: operands, two product registers.
    always_ff @(posedge clk) begin
        case (op)
            A_MULU: begin ma <= {17'd0, a[15:0]}; mb <= {17'd0, b[15:0]}; end
            A_MULS: begin ma <= 33'(signed'(a[15:0])); mb <= 33'(signed'(b[15:0])); end
            A_MULLS, A_MULQS: begin ma <= {a[31], a}; mb <= {b[31], b}; end
            default: begin ma <= {1'b0, a}; mb <= {1'b0, b}; end
        endcase
        p1 <= ma * mb;
        if (t[1] && po inside {A_MULU, A_MULS, A_MULL, A_MULLS, A_MULQ, A_MULQS}) ph <= p1[63:32];
    end
    assign hz = p1[63:32] == 0; assign h1 = p1[63:32] == '1; assign lz = p1[31:0] == 0;

    // Divide: one bit per clock on the absolute values.
    logic [31:0] num, den, quo; logic [32:0] rem; logic [5:0] left; logic qn, rn, busy, fix, ovf, w16, sg; logic [31:0] dq, dr;
    logic [32:0] diff; assign diff = {rem[31:0], num[31]} - {1'b0, den};
    logic [63:0] dd; logic [31:0] dv; logic dset;
    wire is_div = po inside {A_DIVUW, A_DIVSW, A_DIVUL, A_DIVSL, A_DIVUQ, A_DIVSQ};
    always_ff @(posedge clk) begin
        fix <= 1'b0; dset <= 1'b0;
        if (t[0] && is_div) begin                                    // sign and size
            w16 <= po inside {A_DIVUW, A_DIVSW}; sg <= po inside {A_DIVSW, A_DIVSL, A_DIVSQ};
            dd <= po == A_DIVUQ || po == A_DIVSQ ? {lat, pb} : {{32{po != A_DIVUL && po != A_DIVUW && pb[31]}}, pb};
            dv <= po == A_DIVUW ? {16'd0, pa[15:0]} : po == A_DIVSW ? 32'(signed'(pa[15:0])) : pa;
        end
        if (t[1] && is_div) begin dset <= 1'b1; qn <= sg && (dd[63] ^ dv[31]); rn <= sg && dd[63]; dd <= sg && dd[63] ? -dd : dd; dv <= sg && dv[31] ? -dv : dv; end
        if (dset) begin
            den <= dv; quo <= '0; left <= w16 ? 6'd16 : 6'd32; busy <= 1'b1;
            rem <= {1'b0, w16 ? {16'd0, dd[31:16]} : dd[63:32]}; num <= w16 ? {dd[15:0], 16'd0} : dd[31:0];
        end else if (busy) begin
            if (left == (w16 ? 6'd16 : 6'd32)) ovf <= rem[31:0] >= den;
            left <= left - 6'd1; num <= {num[30:0], 1'b0}; quo <= {quo[30:0], !diff[32]};
            rem <= diff[32] ? {rem[31:0], num[31]} : diff;
            if (left == 6'd1) begin busy <= 1'b0; fix <= 1'b1; end
        end
        if (fix) begin
            dq <= qn ? -quo : quo; dr <= rn ? -rem[31:0] : rem[31:0];
            ovf <= ovf || (sg && (w16 ? quo[15:0] > (qn ? 16'h8000 : 16'h7FFF) : quo > (qn ? 32'h80000000 : 32'h7FFFFFFF)));
        end
        if (rst || (t[0] && is_div)) begin busy <= 1'b0; fix <= 1'b0; dset <= 1'b0; end
    end
    logic fix_q; always_ff @(posedge clk) fix_q <= fix && !start;

    // Extended and decimal arithmetic.
    logic [32:0] s; logic [31:0] p, q; logic as, ci; logic [4:0] lo, lo_q, hi; logic [3:0] bph, bqh;
    always_comb begin
        as = po != A_ADDX;
        p = po == A_NEGX ? 32'd0 : high(pb, ps); q = high(po == A_NEGX ? pb : pa, ps);
        ci = px;
        s = as ? {1'b0, p} - {1'b0, q} - 33'(ci ? (ps == 0 ? 33'h1000000 : ps == 1 ? 33'h10000 : 33'd1) : 33'd0)
               : {1'b0, p} + {1'b0, q} + 33'(ci ? (ps == 0 ? 33'h1000000 : ps == 1 ? 33'h10000 : 33'd1) : 33'd0);
        lo = po == A_ABCD ? {1'b0, pb[3:0]} + {1'b0, pa[3:0]} + 5'(px) : {1'b0, po == A_NBCD ? 4'd0 : pb[3:0]} - {1'b0, po == A_NBCD ? pb[3:0] : pa[3:0]} - 5'(px);
        hi = po == A_ABCD ? {1'b0, bph} + {1'b0, bqh} + 5'(lo_q > 5'd9) : {1'b0, bph} - {1'b0, bqh} - 5'(lo_q[4]);
    end
    // Rotates through X: 9, 17 or 33 bits.
    logic [5:0] m; logic [32:0] rin, rout;
    always_comb begin
        rin = ps == 0 ? {24'd0, px, pb[7:0]} : ps == 1 ? {16'd0, px, pb[15:0]} : {px, pb};
        case (ps)
            2'd0: rout = 33'(18'({9'(rin), 9'(rin)} >> k[5:0]));
            2'd1: rout = 33'({17'(rin), 17'(rin)} >> k[5:0]);
            default: rout = 33'({rin, rin} >> k[5:0]);
        endcase
        m = pa[5:0];
        for (int i = 0; i < 7; i++) if (m >= (ps == 0 ? 6'd9 : ps == 1 ? 6'd17 : 6'd33)) m = m - (ps == 0 ? 6'd9 : ps == 1 ? 6'd17 : 6'd33);
        if (po == A_ROXL && m != 0) m = (ps == 0 ? 6'd9 : ps == 1 ? 6'd17 : 6'd33) - m;
    end
    wire [15:0] sum16 = po == A_PACK ? pa[15:0] + k[15:0] : {4'd0, pa[7:4], 4'd0, pa[3:0]} + k[15:0];
    // Bit fields. imm: [5:0] width 1 to 32, [10:6] offset, [13:11] bytes in memory or 0 for a register, [16:14] which.
    wire [5:0] bw = k[5:0]; wire [4:0] bo = k[10:6]; wire [2:0] bn = k[13:11], bop = k[16:14];
    logic [39:0] f40, g40, o40; logic [31:0] f, fm, fi; logic [5:0] lz32; logic fz;
    always_comb begin
        case (bn)
            3'd0: f40 = {pa, pa[31:24]}; 3'd1: f40 = {pa[7:0], 32'd0}; 3'd2: f40 = {pa[15:0], 24'd0}; 3'd3: f40 = {pa[15:0], pb[7:0], 16'd0};
            3'd4: f40 = {pa, 8'd0}; default: f40 = {pa, pb[7:0]};
        endcase
        lz32 = 6'd32; for (int i = 0; i < 32; i++) if (f[i]) lz32 = 6'(31 - i);
    end
    // Bounds
    logic [31:0] cr, cl, ch, d1, d2; logic eq;
    always_ff @(posedge clk) begin
        t <= start ? 8'd1 : {t[6:0], 1'b0}; done <= 1'b0;                 // the result stays: a store may keep EX waiting
        if (start) begin product <= 1'b0; pa <= a; pb <= b; k <= imm; ps <= sz; po <= op; px <= xi; pz <= zi; zs <= 1'b0; zov <= 1'b0; trap <= 1'b0; live <= 1'b1; end
        bph <= po == A_NBCD ? 4'd0 : pb[7:4]; bqh <= po == A_NBCD ? pb[7:4] : pa[7:4]; lo_q <= lo;
        if (live) case (po)
            A_MULU, A_MULS, A_MULL, A_MULLS, A_MULQ, A_MULQS: begin
                c <= 1'b0;
                if (t[0]) begin done <= 1'b1; product <= 1'b1; end   // straight from the multiplier's output register
            end
            A_MULHI: if (t[0]) begin r <= ph; done <= 1'b1; end
            A_LATCH: if (t[0]) begin lat <= pa; r <= pa; done <= 1'b1; end
            A_DIVUW, A_DIVSW, A_DIVUL, A_DIVSL, A_DIVUQ, A_DIVSQ: begin
                c <= 1'b0; vr <= ovf;
                if (t[2] && dv == 0) begin trap <= 1'b1; done <= 1'b1; r <= pb; vr <= 1'b0; live <= 1'b0; end
                if (fix_q) begin done <= 1'b1; r <= ovf ? pb : w16 ? {dr[15:0], dq[15:0]} : dq; zov <= 1'b1; zval <= w16 ? dq[15:0] == 0 : dq == 0; nov <= w16 ? dq[15] : dq[31]; end
            end
            A_REM: if (t[0]) begin r <= ovf ? pb : dr; done <= 1'b1; end
            A_ADDX, A_SUBX, A_NEGX: if (t[0]) begin
                r <= ps == 0 ? {24'd0, s[31:24]} : ps == 1 ? {16'd0, s[31:16]} : s[31:0]; c <= s[32]; xo <= s[32]; zs <= 1'b1; done <= 1'b1;
                vr <= as ? (p[31] ^ q[31]) && (p[31] ^ s[31]) : !(p[31] ^ q[31]) && (p[31] ^ s[31]);
            end
            A_ABCD, A_SBCD, A_NBCD: begin
                zs <= 1'b1; vr <= 1'b0;
                if (t[1]) begin
                    done <= 1'b1; r[31:8] <= '0;
                    if (po == A_ABCD) begin c <= hi > 5'd9; xo <= hi > 5'd9; r[7:0] <= {hi[3:0] + (hi > 5'd9 ? 4'd6 : 4'd0), lo_q[3:0] + (lo_q > 5'd9 ? 4'd6 : 4'd0)}; end
                    else begin c <= hi[4]; xo <= hi[4]; r[7:0] <= {hi[3:0] - (hi[4] ? 4'd6 : 4'd0), lo_q[3:0] - (lo_q[4] ? 4'd6 : 4'd0)}; end
                end
            end
            A_ROXL, A_ROXR: begin
                vr <= 1'b0; if (t[0]) k[5:0] <= m;
                if (t[1]) begin r <= rout[31:0]; c <= ps == 0 ? rout[8] : ps == 1 ? rout[16] : rout[32]; xo <= ps == 0 ? rout[8] : ps == 1 ? rout[16] : rout[32]; done <= 1'b1; end
            end
            A_TAS: if (t[0]) begin r <= {24'd0, 1'b1, pb[6:0]}; vr <= 1'b0; c <= 1'b0; zov <= 1'b1; zval <= pb[7:0] == 0; nov <= pb[7]; done <= 1'b1; end
            A_PACK: if (t[0]) begin r <= {24'd0, sum16[11:8], sum16[3:0]}; done <= 1'b1; end
            A_UNPK: if (t[0]) begin r <= {16'd0, sum16}; done <= 1'b1; end
            A_CHK: if (t[0]) begin
                r <= pb; vr <= 1'b0; c <= 1'b0; zov <= 1'b1; zval <= high(pb, ps) == 0; nov <= top(pb, ps); done <= 1'b1;
                trap <= top(pb, ps) || $signed(high(pb, ps)) > $signed(high(pa, ps));
            end
            A_CMP2: begin
                vr <= 1'b0; zov <= 1'b1;
                if (t[0]) begin
                    cr <= k[0] ? lat : high(lat, ps); cl <= k[0] ? (ps == 0 ? 32'(signed'(pa[7:0])) : ps == 1 ? 32'(signed'(pa[15:0])) : pa) : high(pa, ps);
                    ch <= k[0] ? (ps == 0 ? 32'(signed'(pb[7:0])) : ps == 1 ? 32'(signed'(pb[15:0])) : pb) : high(pb, ps);
                end
                d1 <= cr - cl; d2 <= ch - cl; eq <= cr == cl || cr == ch;
                if (t[2]) begin r <= '0; zval <= eq; c <= d1 > d2; trap <= k[1] && d1 > d2; done <= 1'b1; end
            end
            A_BF: begin
                vr <= 1'b0; c <= 1'b0;
                if (t[0]) begin f <= 32'(({f40, bn == 0 ? pa[23:0] : 24'd0} << bo) >> 32); fm <= bw[5] ? '1 : ~(32'hFFFFFFFF >> bw[4:0]); fi <= bw[5] ? lat : lat << (6'd32 - bw); end
                if (t[1]) begin fi <= bop == 3'd2 ? f ^ fm : bop == 3'd4 ? f & ~fm : bop == 3'd6 ? f | fm : bop == 3'd7 ? (fi & fm) | (f & ~fm) : f;
                    f <= bop == 3'd7 ? fi & fm : f & fm; end
                if (t[2]) begin
                    zov <= 1'b1; zval <= f == 0; nov <= f[31];
                    // Back to where it came from.
                    g40 <= bn == 0 ? 40'({fi, fi} >> bo) : {fi, 8'd0} >> bo; o40 <= {fm, 8'd0} >> bo;
                    case (bop)
                        3'd1: begin r <= f >> (6'd32 - bw); done <= 1'b1; end
                        3'd3: begin r <= $signed(f) >>> (6'd32 - bw); done <= 1'b1; end
                        3'd5: begin r <= {26'd0, lz32 > bw ? bw : lz32}; done <= 1'b1; end
                        default: ;
                    endcase
                end
                if (t[3] && !bop[0] || t[3] && bop == 3'd7) begin
                    done <= 1'b1;
                    g40 <= bn == 0 ? g40 : (g40 & o40) | (f40 & ~o40);
                    r <= bn == 0 ? g40[31:0] : 32'(((g40 & o40) | (f40 & ~o40)) >> (bn == 1 ? 32 : bn == 2 || bn == 3 ? 24 : 8));
                end
            end
            A_BFLO: if (t[0]) begin r <= {24'd0, k[0] ? g40[23:16] : g40[7:0]}; done <= 1'b1; end      // the byte after a word or a long
            default: if (t[0]) done <= 1'b1;
        endcase
        if (done) live <= 1'b0;
        if (rst) begin t <= '0; done <= 1'b0; live <= 1'b0; end
    end
endmodule

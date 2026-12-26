// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: arithmetic, logic and single-bit shift unit.
//
// The result is one clk behind the operands and two behind op and size; the
// flags are one clk behind the result. The inputs hold still for a whole step.
module m68000_alu
    import m68000_pkg::*;
(
    input  logic        clk,
    input  aluop_t      op,
    input  logic [1:0]  size,
    input  logic [31:0] a,          // source
    input  logic [31:0] b,          // destination
    input  logic [4:0]  ccr,        // X N Z V C
    input  logic        cc,         // condition of Scc
    input  logic        sh_en,      // shift ops: shift, or only set the flags
    input  logic        sh_x,       // shift ops: X and the running V and C
    input  logic        sh_v,
    input  logic        sh_c,
    output logic [31:0] r,
    output logic [4:0]  f
);
    wire x_in = ccr[4];

    function automatic logic msb(input logic [31:0] v, input logic [1:0] s);
        case (s)
        SZ_B:    msb = v[7];
        SZ_W:    msb = v[15];
        default: msb = v[31];
        endcase
    endfunction

    function automatic logic zero(input logic [31:0] v, input logic [1:0] s);
        case (s)
        SZ_B:    zero = v[7:0] == 8'd0;
        SZ_W:    zero = v[15:0] == 16'd0;
        default: zero = v == 32'd0;
        endcase
    endfunction

    // ---------------------------------------------------------------- adder
    logic is_sub, use_x, neg;
    always_ff @(posedge clk) begin
        is_sub <= 1'b0;
        use_x  <= 1'b0;
        neg    <= 1'b0;
        case (op)
        A_SUB, A_CMP, A_SUBNF: is_sub <= 1'b1;
        A_ADDX: use_x <= 1'b1;
        A_SUBX: begin is_sub <= 1'b1; use_x <= 1'b1; end
        A_NEG:  begin is_sub <= 1'b1; neg <= 1'b1; end
        A_NEGX: begin is_sub <= 1'b1; neg <= 1'b1; use_x <= 1'b1; end
        default: ;
        endcase
    end
    wire [31:0] add_l   = neg ? 32'd0 : b;          // minuend or first addend
    wire [31:0] add_s   = neg ? b : a;              // subtrahend or second addend
    wire [31:0] add_r   = is_sub ? ~add_s : add_s;
    wire        add_ci  = (use_x & x_in) ^ is_sub;
    wire [31:0] sum     = add_l + add_r + {31'd0, add_ci};
    wire        sum_m   = msb(r, size);           // r is the sum when this counts
    wire        l_m     = msb(add_l, size);
    wire        r_m     = msb(add_r, size);
    wire        carry   = ((l_m & r_m) | ((l_m | r_m) & ~sum_m)) ^ is_sub;
    wire        ovf     = (l_m == r_m) && (sum_m != l_m);

    // ------------------------------------------------------------------ BCD
    // Binary result first, then the decimal correction. N and V come out as
    // the real part leaves them.
    logic [8:0] bcd_bin, bcd_res;
    logic [5:0] bcd_lo;
    logic       bcd_lo_adj, bcd_c, bcd_v;
    wire [7:0]  bcd_l = (op == A_NBCD) ? 8'd0 : b[7:0];
    wire [7:0]  bcd_s = (op == A_NBCD) ? b[7:0] : a[7:0];
    always_comb begin
        if (op == A_ABCD) begin
            bcd_bin    = {1'b0, bcd_l} + {1'b0, bcd_s} + {8'd0, x_in};
            bcd_lo     = {2'b0, bcd_l[3:0]} + {2'b0, bcd_s[3:0]} + {5'd0, x_in};
            bcd_lo_adj = bcd_lo > 6'd9;
            bcd_c      = ({1'b0, bcd_bin} + (bcd_lo_adj ? 10'd6 : 10'd0)) > 10'h09F;
            bcd_res    = bcd_bin + (bcd_lo_adj ? 9'h006 : 9'h000) + (bcd_c ? 9'h060 : 9'h000);
            bcd_v      = ~bcd_bin[7] & bcd_res[7];
        end else begin
            bcd_bin    = {1'b0, bcd_l} - {1'b0, bcd_s} - {8'd0, x_in};
            bcd_lo     = {2'b0, bcd_l[3:0]} - {2'b0, bcd_s[3:0]} - {5'd0, x_in};
            bcd_lo_adj = bcd_lo[5];
            bcd_res    = bcd_bin - (bcd_lo_adj ? 9'h006 : 9'h000) - (bcd_bin[8] ? 9'h060 : 9'h000);
            bcd_c      = bcd_bin[8] | ({1'b0, bcd_bin[7:0]} < (bcd_lo_adj ? 9'h006 : 9'h000));
            bcd_v      = bcd_bin[7] & ~bcd_res[7];
        end
    end

    // --------------------------------------------------------------- shifts
    logic [31:0] sh_r;
    logic        sh_out, sh_left, sh_in;
    always_comb begin
        sh_left = (op == A_ASL) || (op == A_LSL) || (op == A_ROXL) || (op == A_ROL);
        sh_out  = sh_left ? msb(b, size) : b[0];
        case (op)
        A_ASR:          sh_in = msb(b, size);
        A_ROXL, A_ROXR: sh_in = sh_x;
        A_ROL, A_ROR:   sh_in = sh_out;
        default:        sh_in = 1'b0;
        endcase
        if (sh_left) sh_r = {b[30:0], sh_in};
        else case (size)
        SZ_B:    sh_r = {b[31:8], sh_in, b[7:1]};
        SZ_W:    sh_r = {b[31:16], sh_in, b[15:1]};
        default: sh_r = {sh_in, b[31:1]};
        endcase
        if (!sh_en) sh_r = b;
    end

    // -------------------------------------------------------------- results
    wire [4:0]  bitno = (size == SZ_L) ? a[4:0] : {2'b00, a[2:0]};
    wire [31:0] bitm  = 32'd1 << bitno;

    logic [31:0] res;
    always_comb begin
        case (op)
        A_MOVE, A_MOVENF:       res = a;
        A_AND:                  res = a & b;
        A_OR:                   res = a | b;
        A_EOR:                  res = a ^ b;
        A_NOT:                  res = ~b;
        A_CLR:                  res = 32'd0;
        A_ABCD, A_SBCD, A_NBCD: res = {24'd0, bcd_res[7:0]};
        A_EXTW:                 res = {b[31:16], {8{b[7]}}, b[7:0]};
        A_EXTL:                 res = {{16{b[15]}}, b[15:0]};
        A_SWAP:                 res = {b[15:0], b[31:16]};
        A_BTST:                 res = b;
        A_BCHG:                 res = b ^ bitm;
        A_BCLR:                 res = b & ~bitm;
        A_BSET:                 res = b | bitm;
        A_SCC:                  res = {32{cc}};
        A_TAS:                  res = {24'd0, 1'b1, b[6:0]};
        A_ASL, A_LSL, A_ROXL, A_ROL, A_ASR, A_LSR, A_ROXR, A_ROR:
                                res = sh_r;
        default:                res = sum;      // add, subtract, compare
        endcase
    end

    // What the flags need besides the result
    logic bit_z, bcd_cq, bcd_vq;
    always_ff @(posedge clk) begin
        r      <= res;
        bit_z  <= ~|(b & bitm);
        bcd_cq <= bcd_c;
        bcd_vq <= bcd_v;
    end

    wire r_n = msb(r, size);
    wire r_z = zero(r, size);
    always_ff @(posedge clk) begin
        case (op)
        A_ADD, A_SUB, A_NEG:    f <= {carry, r_n, r_z, ovf, carry};
        A_CMP:                  f <= {ccr[4], r_n, r_z, ovf, carry};
        A_ADDX, A_SUBX, A_NEGX: f <= {carry, r_n, r_z & ccr[2], ovf, carry};
        A_MOVE, A_AND, A_OR, A_EOR, A_NOT, A_CLR, A_EXTW, A_EXTL, A_SWAP:
                                f <= {ccr[4], r_n, r_z, 2'b00};
        A_ABCD, A_SBCD, A_NBCD: f <= {bcd_cq, r[7], (r[7:0] == 8'd0) & ccr[2], bcd_vq, bcd_cq};
        A_BTST, A_BCHG, A_BCLR, A_BSET:
                                f <= {ccr[4:3], bit_z, ccr[1:0]};
        A_TAS:                  f <= {ccr[4], b[7], b[7:0] == 8'd0, 2'b00};
        A_ASL, A_LSL, A_ROXL, A_ROL, A_ASR, A_LSR, A_ROXR, A_ROR:
                                f <= {(sh_en && op != A_ROL && op != A_ROR) ? sh_out : sh_x, r_n, r_z,
                                      sh_v | (sh_en && op == A_ASL && (r_n != msb(b, size))),
                                      sh_en ? sh_out : sh_c};
        default:                f <= ccr;
        endcase
    end
endmodule

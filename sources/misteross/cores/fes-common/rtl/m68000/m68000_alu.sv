// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: arithmetic, logic and single-bit shift unit (combinational).
module m68000_alu
    import m68000_pkg::*;
(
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
    always_comb begin
        is_sub = 1'b0;
        use_x  = 1'b0;
        neg    = 1'b0;
        case (op)
        A_SUB, A_CMP, A_SUBNF: is_sub = 1'b1;
        A_ADDX: use_x = 1'b1;
        A_SUBX: begin is_sub = 1'b1; use_x = 1'b1; end
        A_NEG:  begin is_sub = 1'b1; neg = 1'b1; end
        A_NEGX: begin is_sub = 1'b1; neg = 1'b1; use_x = 1'b1; end
        default: ;
        endcase
    end
    wire [31:0] add_l   = neg ? 32'd0 : b;          // minuend or first addend
    wire [31:0] add_s   = neg ? b : a;              // subtrahend or second addend
    wire [31:0] add_r   = is_sub ? ~add_s : add_s;
    wire        add_ci  = (use_x & x_in) ^ is_sub;
    wire [31:0] sum     = add_l + add_r + {31'd0, add_ci};
    wire        sum_m   = msb(sum, size);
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

    logic nz_r;     // N and Z follow the result, V and C clear
    always_comb begin
        nz_r = 1'b0;
        r    = sum;
        f    = ccr;
        case (op)
        A_MOVE:         begin r = a; nz_r = 1'b1; end
        A_MOVENF:       r = a;
        A_ADD, A_SUB, A_NEG:
                        f = {carry, sum_m, zero(sum, size), ovf, carry};
        A_CMP:          f = {ccr[4], sum_m, zero(sum, size), ovf, carry};
        A_ADDX, A_SUBX, A_NEGX:
                        f = {carry, sum_m, zero(sum, size) & ccr[2], ovf, carry};
        A_AND:          begin r = a & b; nz_r = 1'b1; end
        A_OR:           begin r = a | b; nz_r = 1'b1; end
        A_EOR:          begin r = a ^ b; nz_r = 1'b1; end
        A_NOT:          begin r = ~b;    nz_r = 1'b1; end
        A_CLR:          begin r = 32'd0; nz_r = 1'b1; end
        A_ABCD, A_SBCD, A_NBCD: begin
            r = {24'd0, bcd_res[7:0]};
            f = {bcd_c, bcd_res[7], (bcd_res[7:0] == 8'd0) & ccr[2], bcd_v, bcd_c};
        end
        A_EXTW:         begin r = {b[31:16], {8{b[7]}}, b[7:0]}; nz_r = 1'b1; end
        A_EXTL:         begin r = {{16{b[15]}}, b[15:0]}; nz_r = 1'b1; end
        A_SWAP:         begin r = {b[15:0], b[31:16]}; nz_r = 1'b1; end
        A_BTST:         begin r = b;         f[2] = ~|(b & bitm); end
        A_BCHG:         begin r = b ^ bitm;  f[2] = ~|(b & bitm); end
        A_BCLR:         begin r = b & ~bitm; f[2] = ~|(b & bitm); end
        A_BSET:         begin r = b | bitm;  f[2] = ~|(b & bitm); end
        A_SCC:          r = {32{cc}};
        A_TAS: begin
            r = {24'd0, 1'b1, b[6:0]};
            f = {ccr[4], b[7], b[7:0] == 8'd0, 2'b00};
        end
        A_ASL, A_LSL, A_ROXL, A_ROL, A_ASR, A_LSR, A_ROXR, A_ROR: begin
            r    = sh_r;
            f[4] = (sh_en && op != A_ROL && op != A_ROR) ? sh_out : sh_x;
            f[3] = msb(sh_r, size);
            f[2] = zero(sh_r, size);
            f[1] = sh_v | (sh_en && op == A_ASL && (msb(sh_r, size) != msb(b, size)));
            f[0] = sh_en ? sh_out : sh_c;
        end
        default: ;      // A_ADDNF, A_SUBNF
        endcase
        if (nz_r) f = {ccr[4], msb(r, size), zero(r, size), 2'b00};
    end
endmodule

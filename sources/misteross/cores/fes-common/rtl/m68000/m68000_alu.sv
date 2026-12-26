// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: arithmetic, logic and single-bit shift unit.
//
// The result is one clk behind the operands and two behind op and size; the
// flags are one clk behind the result, and so is a decimal result. The inputs
// hold still for a whole step; op, size, cc and sh_go have to be there at its
// start.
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
    input  logic        sh_go,      // shift ops: shift, or only set the flags
    input  logic        sh_x,       // shift ops: X and the running V and C
    input  logic        sh_v,
    input  logic        sh_c,
    output logic [31:0] r,
    output logic [4:0]  f,
    output logic        gt          // word compare: b above a, or it overflowed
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

    // --------------------------------------------------------- adder, logic
    // The second addend is any function of one bit of each operand, as a truth
    // table for {source, destination}. Logic adds it to zero. The source of a
    // bit operation is a mask; TAS is one that sets bit 7.
    wire        is_bit = (op == A_BTST) || (op == A_BCHG) || (op == A_BCLR) || (op == A_BSET) || (op == A_TAS);
    wire [4:0]  bitno  = (op == A_TAS) ? 5'd7 : (size == SZ_L) ? a[4:0] : {2'b00, a[2:0]};
    wire [31:0] bitm   = 32'd1 << bitno;
    wire [31:0] src    = is_bit ? bitm : a;

    typedef enum logic [1:0] { R_SUM, R_LEFT, R_RIGHT, R_SWAP } rsel_t;
    rsel_t      rsel;
    logic [3:0] tt;
    logic       use_b, is_sub, use_x, sh_en;
    always_ff @(posedge clk) begin
        sh_en  <= sh_go;
        rsel   <= R_SUM;
        use_b  <= 1'b0;
        is_sub <= 1'b0;
        use_x  <= 1'b0;
        tt     <= 4'b1100;                          // source
        case (op)
        A_ADD, A_ADDNF:         use_b <= 1'b1;
        A_ADDX, A_ABCD:         begin use_b <= 1'b1; use_x <= 1'b1; end
        A_SUB, A_CMP, A_SUBNF:  begin use_b <= 1'b1; is_sub <= 1'b1; tt <= 4'b0011; end
        A_SUBX, A_SBCD: begin use_b <= 1'b1; is_sub <= 1'b1; use_x <= 1'b1; tt <= 4'b0011; end
        A_NEG:                  begin is_sub <= 1'b1; tt <= 4'b0101; end
        A_NEGX, A_NBCD:         begin is_sub <= 1'b1; use_x <= 1'b1; tt <= 4'b0101; end
        A_AND:                  tt <= 4'b1000;
        A_OR, A_BSET, A_TAS:    tt <= 4'b1110;
        A_EOR, A_BCHG:          tt <= 4'b0110;
        A_NOT:                  tt <= 4'b0101;
        A_CLR:                  tt <= 4'b0000;
        A_BTST:                 tt <= 4'b1010;
        A_BCLR:                 tt <= 4'b0010;
        A_SCC:                  tt <= {4{cc}};
        A_SWAP:                 rsel <= R_SWAP;
        A_ASL, A_LSL, A_ROXL, A_ROL: begin tt <= 4'b1010; if (sh_go) rsel <= R_LEFT; end
        A_ASR, A_LSR, A_ROXR, A_ROR: begin tt <= 4'b1010; if (sh_go) rsel <= R_RIGHT; end
        default: ;                                  // MOVE
        endcase
    end
    wire [31:0] add_l   = use_b ? b : 32'd0;
    logic [31:0] add_r;
    always_comb
        for (int n = 0; n < 32; n++) add_r[n] = tt[{src[n], b[n]}];
    wire        add_ci  = (use_x & x_in) ^ is_sub;
    wire [31:0] sum     = add_l + add_r + {31'd0, add_ci};
    wire        sum_m   = msb(r, size);           // r is the sum when this counts
    wire        l_m     = msb(add_l, size);
    wire        r_m     = msb(add_r, size);
    wire        carry   = ((l_m & r_m) | ((l_m | r_m) & ~sum_m)) ^ is_sub;
    wire        ovf     = (l_m == r_m) && (sum_m != l_m);

    // CHK takes this before the flags are there
    wire        gt_ovf  = (b[15] != a[15]) && (sum[15] != b[15]);
    assign      gt      = gt_ovf || (!sum[15] && sum[15:0] != 16'd0);

    // ------------------------------------------------------------------ BCD
    // The binary result comes from the adder; the decimal correction follows
    // one clk later. N and V come out as the real part leaves them.
    wire        is_bcd  = (op == A_ABCD) || (op == A_SBCD) || (op == A_NBCD);
    logic [7:0] bin;
    logic       bin_c4, bin_c8;                     // carries, or borrows
    logic       bcd_lo, bcd_k, bcd_c;
    logic [3:0] bcd_h;
    logic [7:0] bcd;
    always_comb begin
        if (!is_sub) begin
            bcd_k  = bin[3:0] > 4'd9;               // the correction carries
            bcd_lo = bin_c4 | bcd_k;
            bcd_h  = bin[7:4] + {3'd0, bcd_k};
            bcd_c  = bin_c8 | (bin[7:4] > 4'd9) | (bin[7:4] == 4'd9 && bcd_k);
            bcd    = {bcd_h + (bcd_c ? 4'd6 : 4'd0), bin[3:0] + (bcd_lo ? 4'd6 : 4'd0)};
        end else begin
            bcd_lo = bin_c4;
            bcd_k  = bin_c4 && bin[3:0] < 4'd6;
            bcd_h  = bin[7:4] - {3'd0, bcd_k};
            bcd_c  = bin_c8 | (bin[7:4] == 4'd0 && bcd_k);
            bcd    = {bcd_h - (bin_c8 ? 4'd6 : 4'd0), bin[3:0] - (bcd_lo ? 4'd6 : 4'd0)};
        end
    end
    wire        bcd_v = (bin[7] ^ bcd[7]) & (bin[7] ^ !is_sub);
    always_ff @(posedge clk) begin
        bin    <= sum[7:0];
        bin_c4 <= sum[4] ^ add_l[4] ^ add_r[4] ^ is_sub;
        bin_c8 <= sum[8] ^ add_l[8] ^ add_r[8] ^ is_sub;
    end

    // --------------------------------------------------------------- shifts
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
    end

    // -------------------------------------------------------------- results
    // Bits above the operand size do not matter.
    logic [31:0] res;
    logic        bit_z;
    always_comb begin
        case (rsel)
        R_LEFT:  res = {b[30:0], sh_in};
        R_RIGHT: begin
            res = {sh_in, b[31:1]};
            if (size == SZ_W) res[15] = sh_in;
            if (size == SZ_B) res[7]  = sh_in;
        end
        R_SWAP:  res = {b[15:0], b[31:16]};
        default: res = sum;
        endcase
        if (is_bcd) res[7:0] = bcd;
    end
    always_ff @(posedge clk) begin
        r     <= res;
        bit_z <= ~|(b & bitm);
    end

    wire r_n = msb(r, size);
    wire r_z = zero(r, size);
    always_ff @(posedge clk) begin
        case (op)
        A_ADD, A_SUB, A_NEG:    f <= {carry, r_n, r_z, ovf, carry};
        A_CMP:                  f <= {ccr[4], r_n, r_z, ovf, carry};
        A_ADDX, A_SUBX, A_NEGX: f <= {carry, r_n, r_z & ccr[2], ovf, carry};
        A_MOVE, A_AND, A_OR, A_EOR, A_NOT, A_CLR, A_SWAP:
                                f <= {ccr[4], r_n, r_z, 2'b00};
        A_ABCD, A_SBCD, A_NBCD: f <= {bcd_c, bcd[7], (bcd == 8'd0) & ccr[2], bcd_v, bcd_c};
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

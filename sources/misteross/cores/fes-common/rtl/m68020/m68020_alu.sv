// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: arithmetic, logic, decimal, bit, shift and rotate, with flags.
// b is the destination operand and a the source, count or bit number.
module m68020_alu
    import m68020_pkg::*;
(
    input  aluop_t      op,
    input  size_t       size,
    input  logic [31:0] a, b,
    input  logic        cond,           // for Scc
    input  logic [4:0]  ccr,            // X N Z V C
    output logic [31:0] res,
    output logic [4:0]  nccr
);
    wire x = ccr[4];
    wire [5:0] width = size == SZ_B ? 6'd8 : size == SZ_W ? 6'd16 : 6'd32;
    function automatic logic msb(input logic [31:0] v);
        return size == SZ_B ? v[7] : size == SZ_W ? v[15] : v[31];
    endfunction
    function automatic logic [31:0] trim(input logic [31:0] v);
        return size == SZ_B ? {24'd0, v[7:0]} : size == SZ_W ? {16'd0, v[15:0]} : v;
    endfunction

    // One adder: p + q + carry.
    logic [31:0] p, q, sum;
    logic        ci, sub, co, ov;
    always_comb begin
        sub = 1'b1; p = b; q = ~a; ci = 1'b1;
        case (op)
            A_ADD, A_ADDNF: begin sub = 1'b0; q = a; ci = 1'b0; end
            A_ADDX:  begin sub = 1'b0; q = a; ci = x; end
            A_SUBX:  ci = !x;
            A_NEG:   begin p = '0; q = ~b; end
            A_NEGX:  begin p = '0; q = ~b; ci = !x; end
            default: ;
        endcase
        sum = p + q + {31'd0, ci};
        ov = msb((p ^ sum) & (q ^ sum));
        co = msb((p & q) | ((p | q) & ~sum)) ^ sub;
    end

    // Decimal.
    logic [7:0] bcd;
    logic       bcd_c;
    logic [4:0] lo, hi;
    logic [7:0] bp, bq;
    always_comb begin
        bp = op == A_NBCD ? 8'd0 : b[7:0];
        bq = op == A_NBCD ? b[7:0] : a[7:0];
        if (op == A_ABCD) begin
            lo = {1'b0, bp[3:0]} + {1'b0, bq[3:0]} + {4'd0, x};
            hi = {1'b0, bp[7:4]} + {1'b0, bq[7:4]} + {4'd0, lo > 5'd9};
            bcd_c = hi > 5'd9;
            bcd = {hi[3:0] + (bcd_c ? 4'd6 : 4'd0), lo[3:0] + (lo > 5'd9 ? 4'd6 : 4'd0)};
        end else begin
            lo = {1'b0, bp[3:0]} - {1'b0, bq[3:0]} - {4'd0, x};
            hi = {1'b0, bp[7:4]} - {1'b0, bq[7:4]} - {4'd0, lo[4]};
            bcd_c = hi[4];
            bcd = {hi[3:0] - (hi[4] ? 4'd6 : 4'd0), lo[3:0] - (lo[4] ? 4'd6 : 4'd0)};
        end
    end

    // Shifts and rotates by 0 to 63.
    wire  [5:0]  n = a[5:0];
    wire  [31:0] v = trim(b);
    logic [32:0] shl, shr, sar, rx, rxv;
    logic [31:0] sx, rep, rol, ror, top;
    logic [4:0]  nr;
    logic [5:0]  k;
    logic        asl_v;
    always_comb begin
        sx  = size == SZ_B ? {{24{b[7]}}, b[7:0]} : size == SZ_W ? {{16{b[15]}}, b[15:0]} : b;
        shl = {1'b0, v} << n;
        shr = {v, 1'b0} >> n;
        sar = 33'($signed({sx, 1'b0}) >>> n);
        rep = size == SZ_B ? {4{b[7:0]}} : size == SZ_W ? {2{b[15:0]}} : b;
        nr  = n[4:0];
        rol = (rep << nr) | (rep >> (6'd32 - {1'b0, nr}));
        ror = (rep >> nr) | (rep << (6'd32 - {1'b0, nr}));
        // Rotate through X: 9, 17 or 33 bits.
        k = n;
        for (int i = 0; i < 6; i++) if (k > width) k = k - width - 6'd1;
        if (op == A_ROXR && k != 0) k = width + 6'd1 - k;
        rxv = {1'b0, v} | (33'(x) << width);
        rx  = (rxv << k) | (rxv >> (width + 6'd1 - k));
        // ASL overflows if the sign was ever different on the way.
        top = b << (6'd32 - width);
        asl_v = n >= width ? v != 0 : n == 0 ? 1'b0 :
                !((top >> (6'd31 - n)) == 0 || (~top >> (6'd31 - n)) == 0);
    end

    // Bits. The number is modulo 32 in a register and modulo 8 in memory.
    wire [4:0]  bit_n = size == SZ_L ? a[4:0] : {2'b00, a[2:0]};
    wire [31:0] bit_m = 32'd1 << bit_n;
    wire [15:0] packed_sum = op == A_PACK ? b[15:0] + a[15:0] : {4'd0, b[7:4], 4'd0, b[3:0]} + a[15:0];

    logic nz_from_res, clear_z_only;
    always_comb begin
        res = sum; nccr = ccr; nz_from_res = 1'b1; clear_z_only = 1'b0;
        nccr[1:0] = 2'b00;
        case (op)
            A_ADD, A_SUB, A_NEG: begin nccr[1] = ov; nccr[0] = co; nccr[4] = co; end
            A_CMP:               begin nccr[1] = ov; nccr[0] = co; end
            A_ADDX, A_SUBX, A_NEGX: begin nccr[1] = ov; nccr[0] = co; nccr[4] = co; clear_z_only = 1'b1; end
            A_ADDNF, A_SUBNF:    begin nccr = ccr; nz_from_res = 1'b0; end
            A_MOVE:  res = a;
            A_AND:   res = b & a;
            A_OR:    res = b | a;
            A_EOR:   res = b ^ a;
            A_NOT:   res = ~b;
            A_CLR:   res = '0;
            A_ABCD, A_SBCD, A_NBCD: begin
                res = {24'd0, bcd}; nccr[0] = bcd_c; nccr[4] = bcd_c; clear_z_only = 1'b1;
            end
            A_EXTW:  res = {b[31:16], {8{b[7]}}, b[7:0]};
            A_EXTL:  res = {{16{b[15]}}, b[15:0]};
            A_EXTB:  res = {{24{b[7]}}, b[7:0]};
            A_SWAP:  res = {b[15:0], b[31:16]};
            A_TAS:   res = {24'd0, 1'b1, b[6:0]};
            A_SCC:   begin res = {32{cond}}; nccr = ccr; nz_from_res = 1'b0; end
            A_BTST, A_BCHG, A_BCLR, A_BSET: begin
                nccr = ccr; nccr[2] = (b & bit_m) == 0; nz_from_res = 1'b0;
                res = op == A_BCHG ? b ^ bit_m : op == A_BCLR ? b & ~bit_m : op == A_BSET ? b | bit_m : b;
            end
            A_PACK:  begin res = {24'd0, packed_sum[11:8], packed_sum[3:0]}; nccr = ccr; nz_from_res = 1'b0; end
            A_UNPK:  begin res = {16'd0, packed_sum}; nccr = ccr; nz_from_res = 1'b0; end
            A_ASL, A_LSL: begin
                res = shl[31:0]; nccr[0] = 33'(shl >> width) != 0 && shl[width];
                if (n != 0) nccr[4] = nccr[0];
                nccr[1] = op == A_ASL && asl_v;
            end
            A_LSR:   begin res = shr[32:1]; nccr[0] = shr[0]; if (n != 0) nccr[4] = shr[0]; end
            A_ASR:   begin res = sar[32:1]; nccr[0] = sar[0]; if (n != 0) nccr[4] = sar[0]; end
            A_ROL:   begin res = rol; nccr[0] = n != 0 && rol[0]; end
            A_ROR:   begin res = ror; nccr[0] = n != 0 && msb(ror); end
            A_ROXL, A_ROXR: begin res = rx[31:0]; nccr[4] = rx[width]; nccr[0] = rx[width]; end
            default: ;
        endcase
        if (nz_from_res) begin
            nccr[3] = msb(op == A_TAS ? b : res);
            nccr[2] = trim(op == A_TAS ? b : res) == 0 && (!clear_z_only || ccr[2]);
        end
    end
endmodule

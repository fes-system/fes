// SPDX-License-Identifier: GPL-3.0-or-later
// The ALU, shifter and flags of EX, one clock.
module fast68k_alu import fast68k_pkg::*; (
    input  alu_t op, input logic [1:0] sz, input logic [31:0] a, b, input logic cond,
    output logic [31:0] r, y, output logic n, v, c, z_other, z_only, x_we       // y: a shift's result, 0 for everything else, which is in r. z_only: of the flags just Z changes, to z_other
);
    logic sub; logic [32:0] s; logic [16:0] s16; logic [8:0] s8;
    assign sub = op != A_ADD;
    wire [31:0] p = op == A_NEG ? 32'd0 : b;
    wire [31:0] q = op == A_NEG ? b : a;
    assign s = {1'b0, p} + {1'b0, sub ? ~q : q} + 33'(sub);
    assign s16 = {1'b0, p[15:0]} + {1'b0, sub ? ~q[15:0] : q[15:0]} + 17'(sub);
    assign s8 = {1'b0, p[7:0]} + {1'b0, sub ? ~q[7:0] : q[7:0]} + 9'(sub);
    // Shifts by up to 63. Right shifts and rotates use one funnel; left shifts go through it mirrored.
    logic [5:0] sh; logic left, right; logic [31:0] w, m; logic fill, sc, sv;
    function automatic logic [31:0] mirror(input logic [31:0] i); for (int k = 0; k < 32; k++) mirror[k] = i[31 - k]; endfunction
    logic [4:0] rot; logic [31:0] rotated, mask, top, diff;
    always_comb begin
        sh = a[5:0]; left = op == A_LSL || op == A_ASL || op == A_ROL; right = op == A_LSR || op == A_ASR || op == A_ROR;
        fill = op == A_ASR && (sz == 0 ? b[7] : sz == 1 ? b[15] : b[31]);
        w = sz == 0 ? {24'd0, b[7:0]} : sz == 1 ? {16'd0, b[15:0]} : b;
        if (op == A_ROL || op == A_ROR) w = sz == 0 ? {4{b[7:0]}} : sz == 1 ? {2{b[15:0]}} : b;
        m = left ? mirror(w) : w;
        rot = sh[4:0];
        rotated = 32'({m, m} >> rot);
        mask = sh[5] ? 32'd0 : (right && sz == 0 ? 32'hFF : right && sz == 1 ? 32'hFFFF : 32'hFFFFFFFF) >> rot;    // the rest is fill
        if (op == A_ROL || op == A_ROR) mask = '1;
        y = ({32{left}} & mirror(rotated & mask)) | ({32{right}} & ((rotated & mask) | ({32{fill}} & ~mask)));
        // The last bit out: for left shifts of short operands it is above the operand.
        sc = 1'b0;
        if (sh != 0) begin
            if (op == A_ROL) sc = y[0];
            else if (op == A_ROR) sc = sz == 0 ? y[7] : sz == 1 ? y[15] : y[31];
            else if (left) sc = sz == 0 ? y[8] && sh <= 6'd8 : sz == 1 ? y[16] && sh <= 6'd16 : sh <= 6'd32 && b[5'(6'd32 - sh)];
            else sc = sh <= (sz == 0 ? 6'd8 : sz == 1 ? 6'd16 : 6'd32) ? w[5'(sh - 6'd1)] : fill;
        end
        // ASL overflows if the sign was ever different on the way.
        top = sz == 0 ? {b[7:0], 24'd0} : sz == 1 ? {b[15:0], 16'd0} : b;
        for (int k = 0; k < 32; k++) diff[k] = (top[31 - k] != top[31]) && 6'(k) <= sh;
        sv = op == A_ASL && (diff != 0 || (top[31] && sh >= (sz == 0 ? 6'd8 : sz == 1 ? 6'd16 : 6'd32)));
    end
    logic [4:0] bit_n; assign bit_n = sz == 2'd2 ? a[4:0] : {2'b00, a[2:0]};
    assign x_we = !(op inside {A_ASL, A_LSL, A_LSR, A_ASR}) || sh != 0;
    always_comb begin
        v = 1'b0; c = 1'b0; z_only = 1'b0; z_other = !b[bit_n];
        case (op)
            A_ADD, A_SUB, A_CMP, A_NEG: begin
                r = s[31:0];
                case (sz)
                    2'd0: begin c = s8[8] ^ sub; v = (p[7] ^ q[7] ^ !sub) && (p[7] ^ s8[7]); end
                    2'd1: begin c = s16[16] ^ sub; v = (p[15] ^ q[15] ^ !sub) && (p[15] ^ s16[15]); end
                    default: begin c = s[32] ^ sub; v = (p[31] ^ q[31] ^ !sub) && (p[31] ^ s[31]); end
                endcase
            end
            A_DBCC: r = cond ? b : b - 32'd1;
            A_AND: r = a & b;
            A_OR:  r = a | b;
            A_EOR: r = a ^ b;
            A_NOT: r = ~b;
            A_EXTW: r = {b[31:16], {8{a[7]}}, a[7:0]};
            A_EXTL: r = 32'(signed'(a[15:0]));
            A_EXTBL: r = 32'(signed'(a[7:0]));
            A_SWAP: r = {a[15:0], a[31:16]};
            A_ASL, A_LSL, A_LSR, A_ASR, A_ROL, A_ROR: begin r = 32'd0; c = sc; v = sv; end
            A_BTST: begin r = b; z_only = 1'b1; end
            A_BCHG: begin r = b ^ (32'd1 << bit_n); z_only = 1'b1; end
            A_BCLR: begin r = b & ~(32'd1 << bit_n); z_only = 1'b1; end
            A_BSET: begin r = b | (32'd1 << bit_n); z_only = 1'b1; end
            A_SCC: r = {32{cond}};
            default: r = a;
        endcase
        n = sz == 0 ? r[7] || y[7] : sz == 1 ? r[15] || y[15] : r[31] || y[31];
    end
endmodule

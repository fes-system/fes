// SPDX-License-Identifier: MIT
package fes_x87_pkg;
    // Decoded arithmetic interface, not ESC opcodes. Architectural state,
    // loads/stores, exception masks and retirement belong to the CPU adapter.
    typedef enum logic [2:0] {
        OP_ADD, OP_SUB, OP_MUL, OP_DIV, OP_SQRT, OP_CMP, OP_UCMP
    } op_t;
    typedef struct packed {
        logic sign;
        logic signed [17:0] exponent; // biased; normal minimum is 1
        logic [63:0] significand;     // normalized except for zero
        logic is_zero, is_denormal, is_inf, is_nan, is_unsupported;
    } unpack_t;
    typedef struct packed {
        op_t op;
        logic [1:0] pc, rc; // x87 CW bits 9:8 and 11:10
        logic [3:0] slot;
        unpack_t ua, ub; // shared registered front-end normalization
    } request_t;
    typedef struct packed {
        logic [3:0] slot;
        logic [1:0] pc, rc;
        logic sign;
        logic signed [17:0] exponent; // biased; bit 66 is the integer bit
        logic [66:0] significand;     // 64 retained bits, guard/round/sticky
        logic special;
        logic [79:0] value;
        logic [5:0] flags;            // PE UE OE ZE DE IE
        logic [2:0] cc;               // C3 C2 C0; meaningful for compare only
    } raw_t;
    typedef struct packed {
        logic [3:0] slot;
        logic [79:0] value;
        logic [5:0] flags;
        logic [2:0] cc;
        logic incremented;            // C1: magnitude rounded upward
    } result_t;

    function automatic logic is_zero(input logic [79:0] x);
        return x[78:64] == 0 && x[63:0] == 0;
    endfunction
    function automatic logic is_denormal(input logic [79:0] x);
        return x[78:64] == 0 && x[63:0] != 0;
    endfunction
    function automatic logic is_inf(input logic [79:0] x);
        return x[78:64] == 15'h7fff && x[63:0] == 64'h8000000000000000;
    endfunction
    function automatic logic is_nan(input logic [79:0] x);
        return x[78:64] == 15'h7fff && x[63] && x[62:0] != 0;
    endfunction
    function automatic logic is_snan(input logic [79:0] x);
        return is_nan(x) && !x[62];
    endfunction
    function automatic logic is_unsupported(input logic [79:0] x);
        return x[78:64] != 0 && !x[63];
    endfunction
    // Balanced leading-zero tree; barrel shifting is a separate register
    // stage in the front end. Zero needs no shift.
    function automatic logic [5:0] normalization_shift(input logic [63:0] x);
        logic [31:0] v32;
        logic [15:0] v16;
        logic [7:0] v8;
        logic [3:0] v4;
        logic [1:0] v2;
        logic [5:0] n;
        n[5] = ~|x[63:32];
        v32 = n[5] ? x[31:0] : x[63:32];
        n[4] = ~|v32[31:16];
        v16 = n[4] ? v32[15:0] : v32[31:16];
        n[3] = ~|v16[15:8];
        v8 = n[3] ? v16[7:0] : v16[15:8];
        n[2] = ~|v8[7:4];
        v4 = n[2] ? v8[3:0] : v8[7:4];
        n[1] = ~|v4[3:2];
        v2 = n[1] ? v4[1:0] : v4[3:2];
        n[0] = ~v2[1];
        return x == 0 ? 6'd0 : n;
    endfunction
    function automatic unpack_t make_unpack(
        input logic [79:0] x,
        input logic [63:0] sig,
        input logic signed [17:0] exp
    );
        unpack_t u;
        u.sign = x[79];
        u.exponent = exp;
        u.significand = sig;
        u.is_zero = is_zero(x);
        u.is_denormal = is_denormal(x);
        u.is_inf = is_inf(x);
        u.is_nan = is_nan(x);
        u.is_unsupported = is_unsupported(x);
        return u;
    endfunction
    function automatic logic is_snan_u(input unpack_t u);
        return u.is_nan && !u.significand[62];
    endfunction
    function automatic logic [66:0] shr_sticky(input logic [66:0] x, input logic [17:0] n);
        logic [66:0] v;
        logic [6:0] s;
        logic st;
        if (n >= 18'd67) return {66'd0, |x};
        s = n[6:0];
        v = x;
        st = 1'b0;
        if (s[6]) begin st |= |v[63:0]; v = {64'd0, v[66:64]}; end
        if (s[5]) begin st |= |v[31:0]; v = {32'd0, v[66:32]}; end
        if (s[4]) begin st |= |v[15:0]; v = {16'd0, v[66:16]}; end
        if (s[3]) begin st |= |v[7:0];  v = {8'd0,  v[66:8]};  end
        if (s[2]) begin st |= |v[3:0];  v = {4'd0,  v[66:4]};  end
        if (s[1]) begin st |= |v[1:0];  v = {2'd0,  v[66:2]};  end
        if (s[0]) begin st |= v[0];     v = {1'd0,  v[66:1]};  end
        v[0] |= st;
        return v;
    endfunction
    // x87 NaN propagation: quiet before signalling, then greatest payload;
    // equal payloads prefer the positive sign. Unsupported encodings take
    // precedence and produce the architectural indefinite.
    function automatic logic [79:0] nan_value(input logic [79:0] a, b);
        logic [79:0] n;
        if (is_unsupported(a) || is_unsupported(b)) return 80'hffffc000000000000000;
        if (!is_nan(a)) n = b;
        else if (!is_nan(b)) n = a;
        else if (is_snan(a) != is_snan(b)) n = is_snan(a) ? b : a;
        else if (a[62:0] > b[62:0]) n = a;
        else if (a[62:0] < b[62:0]) n = b;
        else n = a[79] ? b : a;
        n[62] = 1;
        return n;
    endfunction
    function automatic logic [79:0] nan_value_u(input unpack_t a, b);
        unpack_t n;
        if (a.is_unsupported || b.is_unsupported) return 80'hffffc000000000000000;
        if (!a.is_nan) n = b;
        else if (!b.is_nan) n = a;
        else if (is_snan_u(a) != is_snan_u(b)) n = is_snan_u(a) ? b : a;
        else if (a.significand[62:0] > b.significand[62:0]) n = a;
        else if (a.significand[62:0] < b.significand[62:0]) n = b;
        else n = a.sign ? b : a;
        return {n.sign, 15'h7fff, n.significand[63], 1'b1, n.significand[61:0]};
    endfunction
endpackage

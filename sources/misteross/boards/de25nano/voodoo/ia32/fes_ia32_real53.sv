// SPDX-License-Identifier: GPL-3.0-or-later
// Short lane for 53-bit normal operands and exact operations with zero in
// round-to-nearest-even mode. Keep the 80-bit exponent range. The input
// window guarantees that neither overflow nor gradual underflow is
// possible, even for a product or a near cancellation.
module fes_ia32_real53 (
    input logic clk, reset, valid,
    input logic [79:0] a, b,
    input logic [2:0] op,
    input logic [1:0] precision_mode, round_mode,
    input logic [2:0] tag,
    output logic eligible, ready, returned,
    output logic [2:0] slot,
    output logic [79:0] value,
    output logic inexact
);
    import fes_x87_pkg::*;
    function automatic logic normal(input logic [79:0] x);
        return (x[78:76] == 3 || x[78:76] == 4) && x[63] && !(|x[10:0]);
    endfunction
    // With exactly one zero, all non-divisions are exact. Use the
    // normal lane even when the early return slot is already occupied.
    // Two zeroes, division by or of zero, and exceptional encodings
    // keep their signed-zero and exception handling in the x87 unit.
    wire zero = is_zero(a) || is_zero(b);
    wire one_zero = (is_zero(a) && normal(b)) || (is_zero(b) && normal(a));
    assign eligible = precision_mode == 2 && round_mode == 0 &&
                      (op == OP_MUL || op == OP_ADD || op == OP_SUB || op == OP_DIV) &&
                      ((normal(a) && normal(b)) || (op != OP_DIV && one_zero));
    logic [3:0] active;
    logic [2:0] tags [3];
    wire mul = op == OP_MUL;
    wire negative_b = b[79] ^ (op == OP_SUB);
    wire larger = a[78:11] >= b[78:11];
    logic sign1, sign2, sign3, sign4, subtract1, subtract2, mul1, mul2, mul3;
    logic [14:0] exp1, exp2, exp3, exp4;
    logic [52:0] lhs1, rhs1;
    logic [14:0] delta1;
    logic [55:0] lhs2, rhs2;
    logic [56:0] sum3;
    logic [53:0] ll1;
    logic [52:0] lh1, hl1;
    logic [51:0] hh1;
    logic [105:0] ends2, product3;
    logic [53:0] middle2;
    logic [52:0] main4;
    logic guard4, sticky4;
    wire [5:0] distance = delta1 > 55 ? 6'd56 : delta1[5:0];
    wire [111:0] aligned = {rhs1,59'd0} >> distance;
    wire [5:0] zeros = normalization_shift({sum3,7'd0});
    wire [56:0] scaled = sum3 << zeros;
    wire increment = guard4 && (sticky4 || main4[0]);
    wire [53:0] rounded = {1'b0,main4} + {53'd0,increment};

    // A quotient uses a free slot in the last pipeline stage. Its own
    // register holds it across back-to-back sums or products.
    wire dividing = op == OP_DIV;
    wire div_busy, complete, div_sign, div_sticky;
    wire [14:0] div_exp;
    wire [54:0] quotient;
    wire [2:0] div_slot;
    // With at most 26 significant bits per input, the high partial
    // product is the full answer. Reuse its DSP and reserve an idle
    // rounding slot two clocks earlier. Otherwise keep the normal path.
    logic narrow2;
    wire narrow = valid && eligible && !active[1] &&
                  (zero || (mul && !(|a[37:0]) && !(|b[37:0])));
    wire take = complete && !active[2] && !narrow2;
    assign ready = !dividing || !div_busy;
    fes_ia32_fdiv53 divider (
        .clk,.reset,.start(valid && eligible && dividing && ready),.a,.b,.tag,
        .take,.busy(div_busy),.complete,.slot(div_slot),.negative(div_sign),
        .exponent(div_exp),.quotient,.sticky(div_sticky)
    );

    always_ff @(posedge clk) begin
        narrow2 <= !reset && narrow;
        active <= reset ? '0 : {active[2] || narrow2 || take,active[1:0],
                                 valid && eligible && !dividing && !narrow};
        tags[0] <= tag;
        for (int i=1;i<3;i++) tags[i] <= tags[i-1];
        slot <= narrow2 ? tags[0] : take ? div_slot : tags[2];

        // 53 x 53 as four 27-bit or narrower multiplications.
        ll1 <= a[37:11] * b[37:11];
        lh1 <= a[37:11] * b[63:38];
        hl1 <= a[63:38] * b[37:11];
        hh1 <= a[63:38] * b[63:38];
        ends2 <= {hh1,ll1};
        middle2 <= {1'b0,lh1} + {1'b0,hl1};
        product3 <= ends2 + {25'd0,middle2,27'd0};

        // Carry three low bits through alignment. A subtraction with an
        // exponent difference greater than one can shift left at most once.
        lhs1 <= larger ? a[63:11] : b[63:11];
        rhs1 <= larger ? b[63:11] : a[63:11];
        delta1 <= a[78:64] > b[78:64] ? a[78:64]-b[78:64] : b[78:64]-a[78:64];
        subtract1 <= a[79] ^ negative_b;
        subtract2 <= subtract1;
        lhs2 <= {lhs1,3'd0};
        rhs2 <= {aligned[111:57],|aligned[56:0]};
        sum3 <= subtract2 ? {1'b0,lhs2} - {1'b0,rhs2} : {1'b0,lhs2} + {1'b0,rhs2};

        mul1 <= mul;
        mul2 <= mul1;
        mul3 <= mul2;
        sign1 <= mul ? a[79] ^ b[79] : larger ? a[79] : negative_b;
        sign2 <= sign1;
        sign3 <= sign2;
        if (mul) exp1 <= zero ? 15'd0 : a[78:64]+b[78:64]-15'd16383;
        else exp1 <= larger ? a[78:64] : b[78:64];
        exp2 <= exp1;
        exp3 <= exp2;

        sign4 <= sign3 && (mul3 || |sum3);
        if (narrow2) begin
            sign4 <= sign1;
            // Adding or subtracting zero keeps the larger magnitude.
            exp4 <= exp1 + {14'd0,mul1 && hh1[51]};
            main4 <= !mul1 ? lhs1 : hh1[51] ? {hh1,1'b0} : {hh1[50:0],2'b0};
            guard4 <= 0;
            sticky4 <= 0;
        end else if (take) begin
            sign4 <= div_sign;
            exp4 <= div_exp;
            main4 <= quotient[54:2];
            guard4 <= quotient[1];
            sticky4 <= quotient[0] || div_sticky;
        end else if (mul3) begin
            exp4 <= exp3 + {14'd0,product3[105]};
            main4 <= product3[105] ? product3[105:53] : product3[104:52];
            guard4 <= product3[105] ? product3[52] : product3[51];
            sticky4 <= |product3[50:0] || (product3[105] && product3[51]);
        end else begin
            exp4 <= |sum3 ? exp3 + 15'd1 - {9'd0,zeros} : 15'd0;
            main4 <= scaled[56:4];
            guard4 <= scaled[3];
            sticky4 <= |scaled[2:0];
        end
    end
    // Round into the destination register, with the same bypass to the
    // next dependent operation used by the shared execution lane.
    assign value = {sign4,rounded[53] ? exp4 + 15'd1 : exp4,
                    rounded[53] ? rounded[53:1] : rounded[52:0],11'b0};
    assign inexact = guard4 || sticky4;
    assign returned = active[3];
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && narrow2) assert (!active[2] && !take);
    // synthesis translate_on
endmodule

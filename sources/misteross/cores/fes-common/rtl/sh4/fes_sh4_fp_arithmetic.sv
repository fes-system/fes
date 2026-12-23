// Shared binary32/binary64 arithmetic datapath. Single significands use the high 24 bits
// of the double datapath. The low three bits carry guard, round, and sticky.
module fes_sh4_fp_arithmetic (
    input  logic        clk,
    input  logic        reset,
    input  logic        start,
    input  logic        wide,
    input  logic        subtract,
    input  logic        multiply,
    input  logic        divide,
    input  logic        square_root,
    input  logic        reciprocal_root,
    input  logic [2:0]  transfer,
    input  logic        toward_zero,
    input  logic        flush_denormals,
    input  logic [63:0] lhs, rhs,
    input  logic [31:0] addend,
    output logic        done,
    output logic [63:0] value,
    output logic [5:0]  causes, // E V Z O U I
    output logic        normal_operands
);
    typedef enum logic [5:0] {
        IDLE, CLASSIFY, RESOLVE_CLASS, ALIGN, SUM,
        SHIFT_CARRY, NORMALIZE, ROUND, PACK, DONE,
        PRODUCT, MIDDLE, COLUMN_1, COLUMN_2, COLUMN_3,
        COLUMN_4, PRODUCT_NORMALIZE, DIVIDE_PREP, ROOT_PREP,
        DIGIT_TEST, DIGIT_NEXT, DIGIT_RESULT,
        CONVERT, INTEGER_FINE, INTEGER_RESULT,
        MAC_PRODUCT, MAC_ORDER, MAC_ALIGN, RECIPROCAL_PREP,
        NORMALIZE_SHIFT
    } state_t;
    state_t state;
    logic [63:0] packed_payload;
    logic [5:0] result_causes;
    logic [2:0] packed_causes;
    typedef struct packed {
        logic wide_discarded, narrow_discarded;
        logic wide_nearest, narrow_nearest;
    } round_hint_t;
    localparam logic [2:0] ARITHMETIC = 0, CMP_EQ = 1, CMP_GT = 2, FROM_INT = 3,
                           TO_INT = 4, TO_DOUBLE = 5, TO_SINGLE = 6, MAC = 7;

    localparam logic [3:0] ZERO = 0, NORMAL = 1, SUBNORMAL = 2,
                           INFINITY = 3, QUIET_NAN = 4, SIGNALING_NAN = 5;
    logic [31:0] integer_source;
    logic input_wide, result_wide;
    logic [10:0] input_max_exponent;
    logic [31:0] integer_magnitude, integer_truncated;
    logic signed [12:0] single_exponent;
    logic [4:0] integer_shift;
    logic fractions_equal, magnitudes_equal;
    logic compare_a_sign, compare_b_sign, compare_equal, compare_greater;
    logic [3:0] a_class, b_class, addend_class;
    logic mac_product_sign, mac_product_first, mac_tiny_exponent;
    logic mac_large_product, mac_large_addend, mac_small_product, mac_small_addend, mac_min_exponent;
    logic mac_sig_upper_greater, mac_sig_upper_equal, mac_sig_lower_ge;
    logic signed [12:0] mac_exponent, mac_delta;
    logic [55:0] mac_significand, addend_significand;
    logic [12:0] mac_distance;
    logic [10:0] a_exponent, b_exponent, max_exponent;
    logic [51:0] a_fraction, b_fraction;
    logic [52:0] a_sig, b_sig;
    logic a_sign, b_sign, b_input_sign;
    logic b_exponent_greater, exponents_equal, b_fraction_greater;
    logic b_larger, negative, subtract_magnitude;
    logic [5:0] distance;
    logic [10:0] exp_result;
    logic [3:0] normalize_shift;
    logic normalize_more;
    logic [10:0] exp_distance;
    logic [55:0] large_sig, small_sig, norm_sig;
    logic [55:0] aligned_sig;
    logic [55:3] direct_round_sig, round_sig;
    logic [55:0] overflow_sum_sig, product_or_digit_sig;
    round_hint_t aligned_hint_options [0:7];
    round_hint_t aligned_hint, direct_hint, normal_hint, round_hint;
    logic [7:0] fine_jam;
    logic aligned_round, direct_round, pack_discarded;
    logic [53:0] product_a, product_b;
    (* multstyle = "dsp" *) logic [35:0] partial_low, partial_middle, partial_high;
    (* multstyle = "dsp" *) logic [36:0] paired_1, paired_2, paired_3;
    logic [36:0] diagonal_1, diagonal_2_first, diagonal_3;
    logic [37:0] diagonal_2;
    logic [19:0] column_carry;
    logic [37:0] column_1, column_2, column_3;
    logic [33:0] column_4;
    logic [105:0] product_result;
    logic signed [12:0] product_exponent, incremented_product_exponent, normalized_product_exponent;

    logic [55:0] product_significand;
    logic signed [12:0] quotient_exponent, unrounded_exponent;
    logic [12:0] tiny_shift;
    logic [10:0] root_biased_exponent;
    logic [10:0] bias;
    logic [109:0] radicand;
    logic [54:0] digit_value;
    logic [52:0] divisor;
    logic [56:0] remainder, trial_dividend, trial_subtrahend, trial_original, digit_remainder;
    logic [57:0] trial_difference;
    logic [5:0] digits_left;
    logic digit, digit_sticky, digit_root, reciprocal_scaled;
    logic [32:0] narrow_dividend, narrow_one, narrow_two, narrow_extra, narrow_rest;
    logic [33:0] try_one, try_two, try_three;
    logic [1:0] narrow_digit;
    wire narrow_reciprocal_root = reciprocal_root && !wide;
    logic [55:0] digit_significand;
    logic [56:0] sum;
    logic [3:0] leading, left_count;
    logic discarded, wide_increment, narrow_increment;
    logic [53:0] wide_mantissa, wide_rounded, rounded;
    logic [24:0] narrow_mantissa, narrow_rounded;
    logic carry, tiny, overflow_result;
    logic exponent_one, exponent_limit, exponent_carry_limit;
    logic [10:0] exponent_increment;
    logic [10:0] packed_exponent;
    logic [51:0] packed_fraction;
    logic [63:0] result_payload, held_value;
    logic publish_result;

    function automatic logic [3:0] classify(
        input logic [10:0] exponent, max_exp,
        input logic [51:0] fraction
    );
        if (exponent == 0)
            return fraction == 0 || flush_denormals ? ZERO : SUBNORMAL;
        if (exponent == max_exp) begin
            if (fraction == 0)
                return INFINITY;
            return fraction[51] ? SIGNALING_NAN : QUIET_NAN;
        end
        return NORMAL;
    endfunction

    function automatic logic [63:0] pack(
        input logic sign_bit, input logic [10:0] exponent, input logic [51:0] fraction
    );
        return result_wide ? {sign_bit, exponent, fraction} : {32'b0, sign_bit, exponent[7:0], fraction[51:29]};
    endfunction

    assign input_max_exponent = input_wide ? 11'd2047 : 11'd255;
    assign max_exponent = result_wide ? 11'd2047 : 11'd255;
    assign a_sig = {1'b1, a_fraction};
    assign b_sig = {1'b1, b_fraction};
    assign b_sign = b_input_sign ^ subtract;
    assign addend_significand = {1'b1, addend[22:0], 32'b0};
    assign mac_product_sign = a_sign ^ b_sign;
    assign mac_product_first = mac_delta > 0 || (mac_delta == 0 &&
                               (mac_sig_upper_greater || (mac_sig_upper_equal && mac_sig_lower_ge)));
    assign integer_magnitude = integer_source[31] ? -integer_source : integer_source;
    // CLASSIFY already orders the magnitudes for alignment. Equality
    // also includes opposite zeros and two subnormals flushed to zero.
    assign compare_a_sign = a_class != ZERO && a_sign;
    assign compare_b_sign = b_class != ZERO && b_sign;
    assign magnitudes_equal = (a_class == ZERO && b_class == ZERO) || (exponents_equal && fractions_equal);
    assign compare_equal = compare_a_sign == compare_b_sign && magnitudes_equal;
    assign compare_greater = compare_a_sign != compare_b_sign ? !compare_a_sign :
                             !magnitudes_equal && (compare_a_sign ? b_larger : !b_larger);

    assign b_larger = b_exponent_greater || (exponents_equal && b_fraction_greater);
    assign exp_distance = b_larger ? b_exponent - a_exponent : a_exponent - b_exponent;
    // Bit zero holds the shifted bit plus the discarded tail. Prepare
    // the eight possible reductions in parallel with the upper shift.
    for (genvar n = 0; n < 8; n++) begin : fine_jam_options
        assign fine_jam[n] = |small_sig[n:0];
    end
    // A one-hot scale shifts each limb. Register the DSP products on the
    // former aligned_sig edge, then join their non-overlapping bit ranges.
    wire [7:0] align_factor = 8'h80 >> distance[2:0];
    (* multstyle = "dsp" *) logic [25:0] align_low, align_middle;
    (* multstyle = "dsp" *) logic [26:0] align_high;
    logic align_jam;
    wire [62:0] align_scaled = {37'b0, align_low} |
                               {19'b0, align_middle, 18'b0} |
                               {align_high, 36'b0};
    always_ff @(posedge clk) begin
        align_low <= small_sig[18:1] * align_factor;
        align_middle <= small_sig[36:19] * align_factor;
        align_high <= small_sig[55:37] * align_factor;
        align_jam <= fine_jam[distance[2:0]];
    end
    assign aligned_sig = {align_scaled[61:7], align_jam};

    // Classification already gives both operands two edges to reach the
    // product pipeline before any diagonal reads it. Use those edges for
    // the DSP inputs and outputs, without a shared sequencer clock enable.
    always_ff @(posedge clk) begin
        product_a <= {1'b0, a_sig};
        product_b <= {1'b0, b_sig};
    end
    // Independent diagonal pairs can use the native dual-multiply sum.
    // Keep the pipeline edges and the center product used by binary32.
    always_ff @(posedge clk) begin
        partial_low <= product_a[17:0] * product_b[17:0];
        partial_middle <= product_a[35:18] * product_b[35:18];
        partial_high <= product_a[53:36] * product_b[53:36];
        paired_1 <= product_a[17:0] * product_b[35:18] +
                    product_a[35:18] * product_b[17:0];
        paired_2 <= product_a[17:0] * product_b[53:36] +
                    product_a[53:36] * product_b[17:0];
        paired_3 <= product_a[35:18] * product_b[53:36] +
                    product_a[53:36] * product_b[35:18];
    end
    // The registered DSP outputs are ready on entry to PRODUCT. Form
    // the diagonals alongside exponent setup and FMAC classification.
    always_ff @(posedge clk) begin
        if (state == PRODUCT) begin
            diagonal_1 <= paired_1;
            diagonal_2_first <= paired_2;
            diagonal_3 <= paired_3;
        end
        if (state == MIDDLE)
            diagonal_2 <= {1'b0, diagonal_2_first} + {2'b0, partial_middle};
        if (state == COLUMN_3)
            incremented_product_exponent <= product_exponent + 13'sd1;
    end
    assign column_1 = {1'b0, diagonal_1} + {20'b0, partial_low[35:18]};
    assign column_2 = diagonal_2 + {18'b0, column_carry};
    assign column_3 = {1'b0, diagonal_3} + {18'b0, column_carry};
    assign column_4 = partial_high[33:0] + {14'b0, column_carry};
    assign normalized_product_exponent = product_result[105] ? incremented_product_exponent : product_exponent;
    assign bias = wide ? 11'd1023 : 11'd127;
    assign root_biased_exponent = {1'b0, a_exponent[10:1]} + {1'b0, bias[10:1]} + {10'b0, a_exponent[0]};
    assign quotient_exponent = $signed({2'b0, a_exponent}) - $signed({2'b0, b_exponent}) +
                               $signed({2'b0, bias}) - $signed({12'b0, b_fraction_greater});

    // A restoring quotient or square-root digit uses a registered
    // trial subtraction. The following cycle accepts or restores it.
    assign trial_dividend = digit_root ? {remainder[54:0], radicand[109:108]} : remainder;
    assign trial_subtrahend = digit_root ? {digit_value, 2'b01} : {4'b0, divisor};
    assign digit = !trial_difference[57];
    assign digit_remainder = digit ? trial_difference[56:0] : trial_original;
    assign digit_sticky = |remainder || (digit_root && (|radicand));
    assign reciprocal_scaled = digit_value[28:0] != 0;
    assign digit_significand = wide ? {digit_value, digit_sticky} :
                                     {digit_value[25:0], 29'b0, digit_sticky};
    // FSRRA appends two bits d to the partial root q. The trial cost is
    // (4*q + d)^2 - 16*q^2 = 8*q*d + d^2. Before the last pair q has
    // at most 28 bits and the remainder is at most 2*q, so bringing
    // down four radicand bits fits in 33 bits. For division, discard
    // the 23 zero bits of the divisor and double the shifted remainder
    // for the second quotient bit. Select the largest affordable digit.
    // Both narrow phases keep the unshifted residue in bits 56:24.
    // The root starts at zero and RECIPROCAL_PREP replaces the last
    // root residue. Only the next trial needs the phase-specific shift.
    assign narrow_dividend = digit_root ?
        {remainder[52:24], radicand[109:106]} : {remainder[54:23], 1'b0};
    assign narrow_one = digit_root ?
        {2'b0, digit_value[27:0], 3'b001} : {3'b0, divisor[52:23]};
    assign narrow_two = digit_root ?
        {1'b0, digit_value[27:0], 4'b0100} : {2'b0, divisor[52:23], 1'b0};
    // For digit three the root trial is (8*q + 1) + (16*q + 8).
    assign narrow_extra = digit_root ?
        {1'b0, digit_value[27:0], 4'b1000} : {2'b0, divisor[52:23], 1'b0};
    assign try_one = {1'b0, narrow_dividend} - {1'b0, narrow_one};
    assign try_two = {1'b0, narrow_dividend} - {1'b0, narrow_two};
    // Compress the two subtrahends and inverted dividend before the
    // single carry-propagating addition. Complementing the sum yields
    // dividend - one - extra, including the original borrow bit.
    wire [33:0] inverted_dividend = ~{1'b0, narrow_dividend};
    wire [33:0] three_one = {1'b0, narrow_one};
    wire [33:0] three_extra = {1'b0, narrow_extra};
    wire [33:0] three_sum = inverted_dividend ^ three_one ^ three_extra;
    wire [33:0] three_carry = ((inverted_dividend & three_one) |
                              (inverted_dividend & three_extra) |
                              (three_one & three_extra)) << 1;
    assign try_three = ~(three_sum + three_carry);
    assign narrow_digit = !try_three[33] ? 2'd3 : !try_two[33] ? 2'd2 :
                          !try_one[33] ? 2'd1 : 2'd0;
    assign narrow_rest = !try_three[33] ? try_three[32:0] : !try_two[33] ? try_two[32:0] :
                         !try_one[33] ? try_one[32:0] : narrow_dividend;
    assign unrounded_exponent = transfer == TO_SINGLE ? single_exponent : multiply ? normalized_product_exponent : product_exponent;
    assign tiny_shift = $unsigned(13'sd1 - unrounded_exponent);
    assign product_significand = product_result[105] ?
                                 {product_result[105:51], |product_result[50:0]} :
                                 {product_result[104:50], |product_result[49:0]};

    // Shift by up to eight bits per normalize cycle. Close cancellation
    // may take several cycles, keeping the leading-zero path short.
    always_comb begin
        casez (norm_sig[55:48])
            8'b1???????: leading = 0;
            8'b01??????: leading = 1;
            8'b001?????: leading = 2;
            8'b0001????: leading = 3;
            8'b00001???: leading = 4;
            8'b000001??: leading = 5;
            8'b0000001?: leading = 6;
            8'b00000001: leading = 7;
            default: leading = 8;
        endcase
    end
    assign left_count = exp_result > {7'b0, leading} ? leading : exp_result[3:0] - 4'd1;
    // The existing NORMALIZE_SHIFT edge captures the composed product.
    // A one-hot factor keeps each limb's shifted bits disjoint.
    wire [15:0] norm_factor = 16'b1 << normalize_shift;
    (* multstyle = "dsp" *) wire [33:0] norm_low = norm_sig[17:0] * norm_factor;
    (* multstyle = "dsp" *) wire [33:0] norm_middle = norm_sig[35:18] * norm_factor;
    (* multstyle = "dsp" *) wire [35:0] norm_high = norm_sig[55:36] * norm_factor;
    wire [55:0] norm_scaled = {22'b0, norm_low} |
                              {4'b0, norm_middle, 18'b0} |
                              {norm_high[19:0], 36'b0};

    function automatic round_hint_t rounding_hint(
        input logic wide_guard, wide_sticky, wide_low,
        input logic narrow_guard, narrow_sticky, narrow_low
    );
        return {wide_guard || wide_sticky, narrow_guard || narrow_sticky,
                wide_guard && (wide_sticky || wide_low), narrow_guard && (narrow_sticky || narrow_low)};
    endfunction

    function automatic round_hint_t unshifted_hint(input logic [32:0] sig);
        return rounding_hint(sig[2], |sig[1:0], sig[3], sig[31], |sig[30:0], sig[32]);
    endfunction

    // Each ROUND source uses its original producer edge. Compute guard,
    // sticky and nearest-even intent beside the significand, not behind
    // the wide source mux. A left shift inserts zeros, so only the input
    // bits below each shifted cutoff contribute to sticky.
    function automatic round_hint_t left_shift_hint(input logic [32:0] sig, input logic [3:0] shift);
        logic [3:0] wide_low;
        logic [1:0] narrow_top;
        wide_low = sig[3:0] << shift;
        narrow_top = 2'(sig >> (6'd31 - {2'b0, shift}));
        return rounding_hint(wide_low[2], |wide_low[1:0], wide_low[3], narrow_top[0],
                             |(sig[30:0] & (31'h7fff_ffff >> shift)), narrow_top[1]);
    endfunction

    for (genvar n = 0; n < 8; n++) begin : align_round_hint
        // The aligned bit zero includes shifted bit zero and the jam. A
        // reduction over the original prefix accounts for both at once.
        assign aligned_hint_options[n] = rounding_hint(
            small_sig[n+2], |small_sig[n+1:0], small_sig[n+3],
            small_sig[n+31], |small_sig[n+30:0], small_sig[n+32]);
    end

    assign round_sig = aligned_round ? aligned_sig[55:3] : direct_round ? direct_round_sig : norm_sig[55:3];
    assign round_hint = aligned_round ? aligned_hint : direct_round ? direct_hint : normal_hint;
    assign discarded = result_wide ? round_hint.wide_discarded : round_hint.narrow_discarded;
    assign wide_increment = !toward_zero && round_hint.wide_nearest;
    assign narrow_increment = !toward_zero && round_hint.narrow_nearest;
    assign wide_mantissa = {1'b0, round_sig[55:3]};
    assign narrow_mantissa = {1'b0, round_sig[55:32]};

    // A bit toggles only when rounding increments and all lower bits
    // are ones. Reduce each source's lower groups before the source mux.
    // The local lane reduction still shares the selected mantissa, but
    // neither source selection nor sticky intent drives the long prefix.
    for (genvar group = 0; group < 6; ++group) begin : round_wide_group
        logic lower_groups_full;
        if (group == 0) begin : first
            assign lower_groups_full = 1'b1;
        end else begin : later
            assign lower_groups_full = aligned_round ? (&aligned_sig[group*9+2:3]) :
                                       direct_round ? (&direct_round_sig[group*9+2:3]) :
                                                      (&norm_sig[group*9+2:3]);
        end
        for (genvar lane = 0; lane < 9; ++lane) begin : bits
            logic lower_lanes_full;
            if (lane == 0) begin : first
                assign lower_lanes_full = 1'b1;
            end else begin : later
                assign lower_lanes_full = &wide_mantissa[group*9+lane-1:group*9];
            end
            assign wide_rounded[group*9+lane] = wide_mantissa[group*9+lane] ^
                (wide_increment && lower_groups_full && lower_lanes_full);
        end
    end
    for (genvar group = 0; group < 5; ++group) begin : round_narrow_group
        logic lower_groups_full;
        if (group == 0) begin : first
            assign lower_groups_full = 1'b1;
        end else begin : later
            assign lower_groups_full = aligned_round ? (&aligned_sig[group*5+31:32]) :
                                       direct_round ? (&direct_round_sig[group*5+31:32]) :
                                                      (&norm_sig[group*5+31:32]);
        end
        for (genvar lane = 0; lane < 5; ++lane) begin : bits
            logic lower_lanes_full;
            if (lane == 0) begin : first
                assign lower_lanes_full = 1'b1;
            end else begin : later
                assign lower_lanes_full = &narrow_mantissa[group*5+lane-1:group*5];
            end
            assign narrow_rounded[group*5+lane] = narrow_mantissa[group*5+lane] ^
                (narrow_increment && lower_groups_full && lower_lanes_full);
        end
    end
    assign carry = result_wide ? rounded[53] : rounded[24];
    assign tiny = exponent_one && !carry && !(result_wide ? rounded[52] : rounded[23]);
    assign overflow_result = exponent_limit || (carry && exponent_carry_limit);
    assign packed_exponent = tiny ? 11'b0 : carry ? exponent_increment : exp_result;
    assign packed_fraction = result_wide ? (carry ? rounded[52:1] : rounded[51:0]) :
                                    {(carry ? rounded[23:1] : rounded[22:0]), 29'b0};
    // Publish a rounded result on PACK, alongside short paths that
    // complete on DONE. Only the selected payload reaches the CPU.
    always_comb begin
        if (overflow_result) begin
            packed_payload = toward_zero ? pack(negative, max_exponent - 11'd1, '1) :
                                            pack(negative, max_exponent, '0);
            packed_causes = 3'b101;
        end else if (tiny && flush_denormals) begin
            packed_payload = pack(negative, 11'b0, 52'b0);
            packed_causes = 3'b011;
        end else begin
            packed_payload = pack(negative, packed_exponent, packed_fraction);
            packed_causes = {1'b0, tiny && pack_discarded, pack_discarded || reciprocal_root};
        end
    end
    assign done = state == DONE || state == PACK;
    assign causes = state == PACK ? {result_causes[5:3], packed_causes} : result_causes;
    assign publish_result = done && !result_causes[5];
    assign value = !publish_result ? held_value : state == PACK ? packed_payload : result_payload;
    always_ff @(posedge clk) begin
        if (publish_result)
            held_value <= value;
    end
    assign overflow_sum_sig = {sum[56:2], sum[1] || sum[0]};
    assign product_or_digit_sig = transfer == TO_SINGLE ? {a_sig, 3'b0} :
                                  multiply ? product_significand : digit_significand;

    // Sample the fine shift on every alignment edge. Only the last
    // sample, with fewer than eight bits left, reaches SUM or ROUND.
    always_ff @(posedge clk) begin
        aligned_hint <= aligned_hint_options[distance[2:0]];
        aligned_round <= state == ALIGN;
        // Product, divide and carry-out results go directly to ROUND.
        // They do not update the feedback used by iterative normalization.
        direct_round <= state == DIGIT_RESULT || state == PRODUCT_NORMALIZE || (state == SHIFT_CARRY && sum[56]);
        if (state == SHIFT_CARRY) begin
            direct_round_sig <= overflow_sum_sig[55:3];
            direct_hint <= unshifted_hint(overflow_sum_sig[32:0]);
        end else if (state == DIGIT_RESULT || state == PRODUCT_NORMALIZE) begin
            direct_round_sig <= product_or_digit_sig[55:3];
            direct_hint <= unshifted_hint(product_or_digit_sig[32:0]);
        end
        if (state == SHIFT_CARRY)
            normal_hint <= unshifted_hint(sum[32:0]);
        else if (state == NORMALIZE)
            normal_hint <= unshifted_hint(norm_sig[32:0]);
        else if (state == NORMALIZE_SHIFT)
            normal_hint <= left_shift_hint(norm_sig[32:0], normalize_shift);
        if (state == ROUND)
            pack_discarded <= discarded;
    end

    // Prepare both exponent cases in parallel with the significand round.
    // Only its carry remains to select the exponent on the PACK edge.
    always_ff @(posedge clk) begin
        if (state == ROUND) begin
            exponent_increment <= exp_result + 11'd1;
            exponent_one <= exp_result == 11'd1;
            exponent_limit <= exp_result >= max_exponent;
            exponent_carry_limit <= exp_result == (result_wide ? 11'd2046 : 11'd254);
        end
    end

    always_ff @(posedge clk) begin
        case (state)
            IDLE: if (start) begin
                // Format both operands on their capture edge so precision
                // selection is outside the DSP and alignment paths.
                integer_source <= lhs[31:0];
                input_wide <= wide && transfer != TO_DOUBLE;
                if (wide && transfer != TO_DOUBLE) begin
                    {a_sign, a_exponent, a_fraction} <= lhs;
                    {b_input_sign, b_exponent, b_fraction} <= rhs;
                end else begin
                    {a_sign, a_exponent, a_fraction} <= {lhs[31], 3'b0, lhs[30:0], 29'b0};
                    {b_input_sign, b_exponent, b_fraction} <= {rhs[31], 3'b0, rhs[30:0], 29'b0};
                end
                result_wide <= wide && transfer != TO_SINGLE;
                result_causes <= 0;
                digit_root <= square_root || reciprocal_root;
                // FLOAT has an integer source. Other conversions need
                // classification but no binary operand resolution.
                state <= transfer == FROM_INT ? CONVERT : CLASSIFY;
            end
            CLASSIFY: begin
                single_exponent <= $signed({2'b0, a_exponent}) - 13'sd896;
                a_class <= classify(a_exponent, input_max_exponent, a_sig[51:0]);
                b_class <= classify(b_exponent, input_max_exponent, b_sig[51:0]);
                // Register the independent magnitude comparisons before
                // selecting the operand and exponent for alignment.
                b_exponent_greater <= b_exponent > a_exponent;
                exponents_equal <= b_exponent == a_exponent;
                fractions_equal <= a_sig[51:0] == b_sig[51:0];
                b_fraction_greater <= b_sig[51:0] > a_sig[51:0];
                // FTRC only shifts normal values with unbiased exponents
                // 0 through 31. The shift below is relative to bit 21.
                integer_shift <= bias[4:0] + 5'd31 - a_exponent[4:0];
                state <= (transfer inside {TO_INT, TO_DOUBLE, TO_SINGLE}) ? CONVERT : RESOLVE_CLASS;
            end
            RESOLVE_CLASS: begin
                // Only a finite add or subtract consumes these operands.
                // Prepare them while resolving the operand classes.
                negative <= b_larger ? b_sign : a_sign;
                subtract_magnitude <= a_sign != b_sign;
                exp_result <= b_larger ? b_exponent : a_exponent;
                large_sig <= {b_larger ? b_sig : a_sig, 3'b0};
                small_sig <= {b_larger ? a_sig : b_sig, 3'b0};
                distance <= exp_distance >= 11'd56 ? 6'd56 : exp_distance[5:0];
                // FMAC reads the old destination during CLASSIFY. Its class
                // is first consumed on the following PRODUCT edge.
                addend_class <= classify({3'b0, addend[30:23]}, 11'd255, {addend[22:0], 29'b0});
                normal_operands <= digit_root ? a_class == NORMAL && !a_sign :
                                   (transfer == ARITHMETIC && a_class == NORMAL && b_class == NORMAL);
                state <= DONE;
                if (transfer == MAC)
                    state <= PRODUCT;
                else if (transfer == CMP_EQ || transfer == CMP_GT) begin
                    if (a_class == SIGNALING_NAN || b_class == SIGNALING_NAN ||
                        a_class == QUIET_NAN || b_class == QUIET_NAN) begin
                        result_payload <= 0;
                        result_causes[4] <= transfer == CMP_GT || a_class == SIGNALING_NAN ||
                                            b_class == SIGNALING_NAN;
                    end else
                        result_payload <= {63'b0, transfer == CMP_EQ ? compare_equal : compare_greater};
                end else if (a_class == SIGNALING_NAN || (!digit_root && b_class == SIGNALING_NAN)) begin
                    result_payload <= pack(1'b0, max_exponent, 52'h7_ffff_ffff_ffff);
                    result_causes[4] <= 1'b1;
                end else if (a_class == QUIET_NAN || (!digit_root && b_class == QUIET_NAN))
                    result_payload <= pack(1'b0, max_exponent, 52'h7_ffff_ffff_ffff);
                else if (digit_root) begin
                    if (a_sign && a_class != ZERO) begin
                        result_payload <= pack(1'b0, max_exponent, 52'h7_ffff_ffff_ffff);
                        result_causes[4] <= 1'b1;
                    end else if (a_class == SUBNORMAL)
                        result_causes[5] <= 1'b1;
                    else if (a_class == NORMAL)
                        state <= ROOT_PREP;
                    else if (reciprocal_root && a_class == ZERO) begin
                        result_payload <= pack(a_sign, max_exponent, '0);
                        result_causes[3] <= 1'b1;
                    end else
                        result_payload <= pack(a_sign, reciprocal_root ? 11'b0 : a_exponent, '0);
                end else if ((!(multiply || divide) && a_class == INFINITY &&
                              b_class == INFINITY && a_sign != b_sign) ||
                             (multiply && ((a_class == INFINITY && b_class == ZERO) ||
                                           (b_class == INFINITY && a_class == ZERO))) ||
                             (divide && a_class == b_class && (a_class inside {ZERO, INFINITY}))) begin
                    result_payload <= pack(1'b0, max_exponent, 52'h7_ffff_ffff_ffff);
                    result_causes[4] <= 1'b1;
                end else if (a_class == SUBNORMAL || b_class == SUBNORMAL)
                    result_causes[5] <= 1'b1;
                else if (divide) begin
                    if (a_class == INFINITY)
                        result_payload <= pack(a_sign ^ b_sign, max_exponent, 52'b0);
                    else if (b_class == ZERO) begin
                        result_payload <= pack(a_sign ^ b_sign, max_exponent, 52'b0);
                        result_causes[3] <= 1'b1;
                    end else if (a_class == ZERO || b_class == INFINITY)
                        result_payload <= pack(a_sign ^ b_sign, 11'b0, 52'b0);
                    else
                        state <= DIVIDE_PREP;
                end else if (a_class == INFINITY || b_class == INFINITY)
                    result_payload <= pack(multiply ? a_sign ^ b_sign : a_class == INFINITY ? a_sign : b_sign,
                                  max_exponent, 52'b0);
                else if (multiply && (a_class == ZERO || b_class == ZERO))
                    result_payload <= pack(a_sign ^ b_sign, 11'b0, 52'b0);
                else if (a_class == ZERO && b_class == ZERO)
                    result_payload <= pack(a_sign && b_sign, 11'b0, 52'b0);
                else if (a_class == ZERO)
                    result_payload <= pack(b_sign, b_exponent, b_sig[51:0]);
                else if (b_class == ZERO)
                    result_payload <= pack(a_sign, a_exponent, a_sig[51:0]);
                else
                    state <= multiply ? PRODUCT : ALIGN;
            end
            PRODUCT: begin
                negative <= a_sign ^ b_sign;
                product_exponent <= $signed({2'b0, a_exponent}) + $signed({2'b0, b_exponent}) -
                                    (wide ? 13'sd1023 : 13'sd127);
                // Binary32 significands have 29 trailing zeros. Below bit
                // 54 the product is zero, and only the upper half of the
                // middle-limb product carries into column 3. Binary64
                // overwrites both seeds in columns 1 and 2.
                product_result[53:0] <= '0;
                column_carry <= {2'b0, partial_middle[35:18]};
                state <= DONE;
                if (transfer != MAC)
                    state <= input_wide ? MIDDLE : COLUMN_3;
                else if (a_class == SIGNALING_NAN || b_class == SIGNALING_NAN || addend_class == SIGNALING_NAN) begin
                    result_payload <= 64'h7fbf_ffff;
                    result_causes[4] <= 1'b1;
                end else if (a_class == QUIET_NAN || b_class == QUIET_NAN)
                    result_payload <= 64'h7fbf_ffff;
                else if (a_class == SUBNORMAL || b_class == SUBNORMAL)
                    result_causes[5] <= 1'b1;
                else if ((a_class == INFINITY && b_class == ZERO) ||
                         (b_class == INFINITY && a_class == ZERO)) begin
                    result_payload <= 64'h7fbf_ffff;
                    result_causes[4] <= 1'b1;
                end else if (addend_class == QUIET_NAN)
                    result_payload <= 64'h7fbf_ffff;
                else if (addend_class == SUBNORMAL)
                    result_causes[5] <= 1'b1;
                else if (a_class == INFINITY || b_class == INFINITY) begin
                    if (addend_class == INFINITY && mac_product_sign != addend[31]) begin
                        result_payload <= 64'h7fbf_ffff;
                        result_causes[4] <= 1'b1;
                    end else
                        result_payload <= pack(mac_product_sign, 11'd255, '0);
                end else if (addend_class == INFINITY)
                    result_payload <= {32'b0, addend};
                else if (a_class == ZERO || b_class == ZERO)
                    result_payload <= addend_class == ZERO ?
                             pack(mac_product_sign ^ addend[31], '0, '0) : {32'b0, addend};
                else
                    state <= input_wide ? MIDDLE : COLUMN_3;
            end
            MAC_PRODUCT: begin
                // Preserve the full 48-bit product before aligning the addend.
                mac_exponent <= normalized_product_exponent;
                // Classify both exponent inputs before selecting normalization.
                // MAC_ORDER can then choose the significand without a range comparison.
                mac_tiny_exponent <= product_result[105] ? (incremented_product_exponent <= 13'sd0) :
                                                          (product_exponent <= 13'sd0);
                mac_significand <= product_significand;
                mac_delta <= normalized_product_exponent - $signed({5'b0, addend[30:23]});
                // The addend has no bits below its 24-bit significand, so
                // an equal prefix favors the product regardless of its tail.
                // Compare both slices here to keep carry propagation out of
                // the following exponent and significand selection.
                mac_sig_upper_greater <= product_significand[55:44] > addend_significand[55:44];
                mac_sig_upper_equal <= product_significand[55:44] == addend_significand[55:44];
                mac_sig_lower_ge <= product_significand[43:32] >= addend_significand[43:32];
                state <= MAC_ORDER;
            end
            MAC_ORDER: begin
                // Decide the source beside distance, before the next edge
                // loads the wide operands in MAC_ALIGN.
                if (addend_class == ZERO) begin
                    subtract_magnitude <= 0;
                    mac_large_product <= !mac_tiny_exponent;
                    mac_large_addend <= 1'b0;
                    mac_small_product <= mac_tiny_exponent;
                    mac_small_addend <= 1'b0;
                    mac_min_exponent <= mac_tiny_exponent;
                    mac_distance <= mac_tiny_exponent ? $unsigned(13'sd1 - mac_exponent) : 13'd0;
                end else begin
                    subtract_magnitude <= mac_product_sign != addend[31];
                    negative <= mac_product_first ? mac_product_sign : addend[31];
                    mac_large_product <= mac_product_first;
                    mac_large_addend <= !mac_product_first;
                    mac_small_product <= !mac_product_first;
                    mac_small_addend <= mac_product_first;
                    mac_min_exponent <= 1'b0;
                    mac_distance <= $unsigned(mac_product_first ? mac_delta : -mac_delta);
                end
                state <= MAC_ALIGN;
            end
            MAC_ALIGN: begin
                exp_result <= ({11{mac_large_product}} & mac_exponent[10:0]) |
                              ({11{mac_large_addend}} & {3'b0, addend[30:23]}) | {10'b0, mac_min_exponent};
                large_sig <= ({56{mac_large_product}} & mac_significand) | ({56{mac_large_addend}} & addend_significand);
                small_sig <= ({56{mac_small_product}} & mac_significand) | ({56{mac_small_addend}} & addend_significand);
                distance <= mac_distance >= 13'd56 ? 6'd56 : mac_distance[5:0];
                state <= ALIGN;
            end
            CONVERT: begin
                normal_operands <= transfer == FROM_INT || (transfer == TO_SINGLE && a_class == NORMAL);
                state <= DONE;
                case (transfer)
                    FROM_INT: begin
                        if (integer_magnitude == 0)
                            result_payload <= 0;
                        else begin
                            negative <= integer_source[31];
                            norm_sig <= {integer_magnitude, 24'b0};
                            exp_result <= bias + 11'd31;
                            state <= NORMALIZE;
                        end
                    end
                    TO_INT: begin
                        if (a_class == QUIET_NAN || a_class == SIGNALING_NAN ||
                            a_class == INFINITY || a_exponent >= bias + 11'd32) begin
                            result_causes[4] <= 1'b1;
                            result_payload <= a_sign || a_class inside {QUIET_NAN, SIGNALING_NAN} ?
                                     64'h8000_0000 : 64'h7fff_ffff;
                        end else if (a_class == ZERO || a_class == SUBNORMAL || a_exponent < bias)
                            result_payload <= 0;
                        else begin
                            negative <= a_sign;
                            // Bits below 21 are fractional even at exponent 31.
                            // Truncation needs no sticky bit or FP normalization.
                            integer_truncated <= a_sig[52:21] >> {integer_shift[4:3], 3'b0};
                            state <= INTEGER_FINE;
                        end
                    end
                    TO_DOUBLE, TO_SINGLE: begin
                        case (a_class)
                            ZERO: result_payload <= pack(a_sign, '0, '0);
                            INFINITY: result_payload <= pack(a_sign, max_exponent, '0);
                            QUIET_NAN, SIGNALING_NAN: begin
                                result_payload <= pack(1'b0, max_exponent, 52'h7_ffff_ffff_ffff);
                                result_causes[4] <= a_class == SIGNALING_NAN;
                            end
                            SUBNORMAL: result_causes[5] <= 1'b1;
                            NORMAL: begin
                                if (transfer == TO_DOUBLE)
                                    result_payload <= pack(a_sign, a_exponent + 11'd896, a_sig[51:0]);
                                else begin
                                    negative <= a_sign;
                                    state <= PRODUCT_NORMALIZE;
                                end
                            end
                            default: ;
                        endcase
                    end
                    default: ;
                endcase
            end
            INTEGER_FINE: begin
                integer_truncated <= integer_truncated >> integer_shift[2:0];
                state <= INTEGER_RESULT;
            end
            INTEGER_RESULT: begin
                if (integer_truncated[31] && (!negative || integer_truncated[30:0] != 0)) begin
                    result_payload <= negative ? 64'h8000_0000 : 64'h7fff_ffff;
                    result_causes[4] <= 1'b1;
                end else
                    result_payload <= {32'b0, negative ? -integer_truncated : integer_truncated};
                state <= DONE;
            end
            ALIGN: begin
                // Iterative eight-bit shifts fold each group into sticky.
                if (distance >= 8) begin
                    small_sig <= {8'b0, small_sig[55:9], |small_sig[8:0]};
                    distance <= distance - 6'd8;
                end else if (multiply || divide || transfer == TO_SINGLE)
                    state <= ROUND;
                else
                    state <= SUM;
            end
            SUM: begin
                sum <= subtract_magnitude ? {1'b0, large_sig} - {1'b0, aligned_sig} :
                                            {1'b0, large_sig} + {1'b0, aligned_sig};
                state <= SHIFT_CARRY;
            end
            MIDDLE: state <= COLUMN_1;
            COLUMN_1: begin
                product_result[35:0] <= {column_1[17:0], partial_low[17:0]};
                column_carry <= column_1[37:18];
                state <= COLUMN_2;
            end
            COLUMN_2: begin
                product_result[53:36] <= column_2[17:0];
                column_carry <= column_2[37:18];
                state <= COLUMN_3;
            end
            COLUMN_3: begin
                product_result[71:54] <= column_3[17:0];
                column_carry <= column_3[37:18];
                state <= COLUMN_4;
            end
            COLUMN_4: begin
                product_result[105:72] <= column_4;
                state <= transfer == MAC ? MAC_PRODUCT : PRODUCT_NORMALIZE;
            end
            DIVIDE_PREP: begin
                negative <= a_sign ^ b_sign;
                product_exponent <= quotient_exponent;
                divisor <= b_sig;
                remainder <= b_fraction_greater ? {3'b0, a_sig, 1'b0} : {4'b0, a_sig};
                digit_value <= 0;
                digits_left <= wide ? 6'd55 : 6'd26;
                state <= DIGIT_TEST;
            end
            ROOT_PREP: begin
                negative <= 0;
                product_exponent <= $signed({2'b0, root_biased_exponent});
                radicand <= a_exponent[0] ? {1'b0, a_sig, 56'b0} : {a_sig, 57'b0};
                remainder <= 0;
                digit_value <= 0;
                digits_left <= wide ? 6'd55 : reciprocal_root ? 6'd30 : 6'd26;
                state <= DIGIT_TEST;
            end
            DIGIT_TEST: if (narrow_reciprocal_root) begin
                digit_value <= {digit_value[52:0], narrow_digit};
                remainder <= {narrow_rest, 24'b0};
                if (digit_root)
                    radicand <= {radicand[105:0], 4'b0};
                digits_left <= digits_left - 6'd2;
                if (digits_left == 6'd2)
                    state <= digit_root ? RECIPROCAL_PREP : DIGIT_RESULT;
            end else begin
                trial_difference <= {1'b0, trial_dividend} - {1'b0, trial_subtrahend};
                trial_original <= trial_dividend;
                state <= DIGIT_NEXT;
            end
            DIGIT_NEXT: begin
                digit_value <= {digit_value[53:0], digit};
                if (digit_root) begin
                    remainder <= digit_remainder;
                    radicand <= {radicand[107:0], 2'b0};
                end else
                    remainder <= {digit_remainder[55:0], 1'b0};
                digits_left <= digits_left - 6'd1;
                if (digits_left == 6'd1)
                    state <= reciprocal_root && digit_root ? RECIPROCAL_PREP : DIGIT_RESULT;
                else
                    state <= DIGIT_TEST;
            end
            RECIPROCAL_PREP: begin
                // Retain thirty root digits and divide before binary32 rounding.
                divisor <= {digit_value[29:0], 23'b0};
                remainder <= reciprocal_scaled ? 57'h20_0000_0000_0000 : 57'h10_0000_0000_0000;
                product_exponent <= 13'sd254 - product_exponent - $signed({12'b0, reciprocal_scaled});
                digit_root <= 0;
                digit_value <= 0;
                digits_left <= 6'd26;
                state <= DIGIT_TEST;
            end
            DIGIT_RESULT, PRODUCT_NORMALIZE: begin
                if (unrounded_exponent <= 0) begin
                    exp_result <= 11'd1;
                    distance <= tiny_shift >= 13'd56 ? 6'd56 : tiny_shift[5:0];
                    small_sig <= product_or_digit_sig;
                    state <= ALIGN;
                end else begin
                    exp_result <= unrounded_exponent >= $signed({2'b0, max_exponent}) ?
                                  max_exponent : unrounded_exponent[10:0];
                    state <= ROUND;
                end
            end
            SHIFT_CARRY: begin
                norm_sig <= sum[55:0];
                if (sum == 0) begin
                    result_payload <= 0;
                    state <= DONE;
                end else if (sum[56]) begin
                    exp_result <= exp_result + 11'd1;
                    state <= ROUND;
                end else if (sum[55] || exp_result == 1)
                    state <= ROUND;
                else
                    state <= NORMALIZE;
            end
            NORMALIZE: begin
                // Bypass a zero shift. Otherwise register the exponent-clamped
                // count before driving the wide shifter and exponent subtractor.
                if (norm_sig[55] || exp_result == 1)
                    state <= ROUND;
                else begin
                    normalize_shift <= left_count;
                    normalize_more <= leading == 8 && exp_result > 8;
                    state <= NORMALIZE_SHIFT;
                end
            end
            NORMALIZE_SHIFT: begin
                norm_sig <= norm_scaled;
                exp_result <= exp_result - {7'b0, normalize_shift};
                state <= normalize_more ? NORMALIZE : ROUND;
            end
            ROUND: begin
                rounded <= result_wide ? wide_rounded : {29'b0, narrow_rounded};
                state <= PACK;
            end
            PACK: begin
                result_causes <= {result_causes[5:3], packed_causes};
                state <= IDLE;
            end
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase

        // Aborting a state cannot make its scratch writes live. The next
        // accepted operation reloads its inputs before any scratch consumer.
        // Reset still wins on the same edge and preserves the visible status.
        if (reset) begin
            state <= IDLE;
            result_causes <= causes;
            normal_operands <= normal_operands;
        end
    end
endmodule

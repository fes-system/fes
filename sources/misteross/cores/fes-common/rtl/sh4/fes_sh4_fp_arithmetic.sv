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
        PRODUCT, CROSS_HIGH, CROSS_LOW, HIGH, PRODUCT_NORMALIZE,
        DIGIT_TEST, DIGIT_NEXT, DIGIT_RESULT,
        CONVERT, INTEGER_RESULT,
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
    // Keep instruction decode and the parent opcode routing off the
    // signed exponent tests and the small-significand input.
    logic narrow_conversion, product_operation;
    logic input_wide, result_wide;
    logic [10:0] input_max_exponent;
    logic [31:0] integer_magnitude, integer_truncated;
    logic signed [12:0] single_exponent;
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
    // Both exponent biases end in 31. Only the low five bits are
    // used after the conversion range has been checked.
    wire [4:0] integer_shift = 5'd30 - a_exponent[4:0];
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
    logic [26:0] product_a, product_b;
    (* multstyle = "dsp" *) logic [53:0] limb_product;
    logic [53:0] product_acc;
    logic [1:0] product_guard;
    logic product_jam;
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
    logic [55:0] digit_significand;
    logic [56:0] sum;
    logic [3:0] leading, left_count;
    logic discarded, wide_increment, narrow_increment;
    logic [53:0] rounded;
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
    // Compare on the classification edge. The arithmetic path still
    // registers these decisions before ordering significands. Opposite
    // signed zeros and subnormals flushed to zero compare equal.
    wire [3:0] a_kind = classify(a_exponent, input_max_exponent, a_fraction);
    wire [3:0] b_kind = classify(b_exponent, input_max_exponent, b_fraction);
    wire same_exp = a_exponent == b_exponent;
    wire larger_exp = b_exponent > a_exponent;
    wire larger_frac = b_fraction > a_fraction;
    wire larger_magnitude = larger_exp || (same_exp && larger_frac);
    assign fractions_equal = a_fraction == b_fraction;
    assign compare_a_sign = a_kind != ZERO && a_sign;
    assign compare_b_sign = b_kind != ZERO && b_sign;
    assign magnitudes_equal = (a_kind == ZERO && b_kind == ZERO) || (same_exp && fractions_equal);
    assign compare_equal = compare_a_sign == compare_b_sign && magnitudes_equal;
    assign compare_greater = compare_a_sign != compare_b_sign ? !compare_a_sign :
                             !magnitudes_equal && (compare_a_sign ? larger_magnitude : !larger_magnitude);

    assign b_larger = b_exponent_greater || (exponents_equal && b_fraction_greater);
    assign exp_distance = b_larger ? b_exponent - a_exponent : a_exponent - b_exponent;
    // Bit zero holds the shifted bit plus the discarded tail. Prepare
    // the eight possible reductions in parallel with the upper shift.
    for (genvar n = 0; n < 8; n++) begin : fine_jam_options
        assign fine_jam[n] = |small_sig[n:0];
    end
    // A one-hot scale shifts each limb. Register the DSP products on the
    // former aligned_sig edge, then join their non-overlapping bit ranges.
    // Load the DSP coefficient alongside the shift distance. The ALIGN
    // loop removes eight positions per step, so its low three bits and
    // the coefficient stay fixed. A saturated shift of 56 selects bit 7.
    logic [7:0] align_factor;
    function automatic logic [7:0] fine_factor(input logic [12:0] amount);
        return amount >= 13'd56 ? 8'h80 : (8'h80 >> amount[2:0]);
    endfunction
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
`ifdef VERILATOR
    always @(posedge clk) if (!reset && (state == ALIGN || (state == CONVERT && transfer == TO_INT)))
        assert (align_factor == (8'h80 >> distance[2:0]));
`endif
    assign aligned_sig = {align_scaled[61:7], align_jam};
    assign integer_truncated = aligned_sig[55:24];

    // Split a 53-bit significand into 27 high bits and 26 low bits.
    // In binary32 both low limbs are zero, so the first product is
    // already exact, including the low bits consumed by FMAC. Wide
    // operations reuse the multiplier for LL, HL, LH and HH in order.
    always_ff @(posedge clk) begin
        // Binary32 needs only the leading 24 bits. Load that one
        // product on dispatch, in parallel with classification inputs.
        // The wide path still starts LL after operand capture.
        if (state == IDLE) begin
            product_a <= {1'b1, lhs[22:0], 3'b0};
            product_b <= {1'b1, rhs[22:0], 3'b0};
        end else begin
            product_a <= input_wide && (state == CLASSIFY || state == PRODUCT) ?
                         {1'b0, a_sig[25:0]} : a_sig[52:26];
            product_b <= input_wide && (state == CLASSIFY || state == RESOLVE_CLASS) ?
                         {1'b0, b_sig[25:0]} : b_sig[52:26];
        end
        limb_product <= product_a * product_b;
        if (state == RESOLVE_CLASS)
            incremented_product_exponent <= product_exponent + 13'sd1;
    end
    // Each shifted accumulator contributes its low 26 bits to the
    // completed product before passing its carry into the next column.
    // The cross sum, including LL's carry, is less than 2^54.
    wire [53:0] column_base = state == CROSS_LOW ? product_acc : {26'b0, product_acc[53:26]};
    always_ff @(posedge clk) begin
        if (state == PRODUCT || state == RESOLVE_CLASS) begin
            product_acc <= limb_product;
            product_guard <= 0;
            product_jam <= 0;
        end else if (state == CROSS_HIGH || state == CROSS_LOW || state == HIGH) begin
            product_acc <= column_base + limb_product;
            // Regardless of the normalization choice, bits 49:0
            // contribute only sticky information. Jam once per limb.
            if (state == CROSS_HIGH)
                product_jam <= |product_acc[25:0];
            if (state == HIGH) begin
                product_guard <= product_acc[25:24];
                product_jam <= product_jam || |product_acc[23:0];
            end
        end
    end
    assign product_result = {product_acc, product_guard, 49'b0, product_jam};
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
    // Each root step consumes two radicand bits per digit. The last
    // digit has shifted out all 110 bits in double precision and all
    // 24 significant bits plus alignment in single precision.
    assign digit_sticky = |remainder;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && state == DIGIT_RESULT && digit_root)
        assert (radicand == 0);
`endif
    assign reciprocal_scaled = digit_value[28:0] != 0;
    assign digit_significand = wide ? {digit_value, digit_sticky} :
                                     {digit_value[25:0], 29'b0, digit_sticky};
    // All single-precision operations have even digit counts. FSQRT
    // needs 26 root digits and FSRRA needs 30. FDIV uses a 24-bit
    // divisor with 29 trailing zeros, fitting the same path as the
    // 30-bit reciprocal divisor. The final sticky test is unchanged.
    // Append two bits d to the partial root q. The trial cost is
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
    assign unrounded_exponent = narrow_conversion ? single_exponent : product_operation ? normalized_product_exponent : product_exponent;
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
    logic [15:0] norm_factor;
    // NORMALIZE_SHIFT reads the factor and count from the same
    // NORMALIZE edge. Keep the one-hot decode off the DSP input.
    always_ff @(posedge clk)
        norm_factor <= 16'b1 << left_count;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && state == NORMALIZE_SHIFT)
        assert (norm_factor == (16'b1 << normalize_shift));
`endif
    // Each product owns a disjoint output slice. Include the 15
    // lower input bits that can shift into it, avoiding an OR of
    // adjacent DSP results on the feedback path to norm_sig.
    (* multstyle = "dsp" *) wire [26:0] norm_low = norm_sig[26:0] * norm_factor;
    (* multstyle = "dsp" *) wire [26:0] norm_mid = norm_sig[38:12] * norm_factor;
    (* multstyle = "dsp" *) wire [26:0] norm_upper = norm_sig[50:24] * norm_factor;
    (* multstyle = "dsp" *) wire [19:0] norm_high = norm_sig[55:36] * norm_factor;
    wire [55:0] norm_scaled = {norm_high[19:15], norm_upper[26:15], norm_mid[26:15], norm_low};
    wire unused_norm = &{1'b0, norm_high[14:0], norm_upper[14:0], norm_mid[14:0]};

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
    // Both precision modes share the leading 24 bits. The low 29
    // bits contribute a carry only for binary64 round-to-nearest.
    // Test that carry before selecting a source so neither half
    // waits for a 53-bit incrementer to propagate.
    wire low_full = aligned_round ? (&aligned_sig[31:3]) :
                    direct_round ? (&direct_round_sig[31:3]) : (&norm_sig[31:3]);
    wire increment_high = result_wide ? wide_increment && low_full : narrow_increment;
    wire [28:0] rounded_low = round_sig[31:3] + {28'b0, wide_increment};
    wire [24:0] rounded_high = {1'b0, round_sig[55:32]} + {24'b0, increment_high};
    assign carry = rounded[53];
    assign tiny = exponent_one && !carry && !rounded[52];
    assign overflow_result = exponent_limit || (carry && exponent_carry_limit);
    assign packed_exponent = tiny ? 11'b0 : carry ? exponent_increment : exp_result;
    // A rounding carry leaves a zero fraction. pack() ignores
    // the low 29 bits for binary32 including at exact overflow.
    assign packed_fraction = rounded[51:0];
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
    wire comparison = transfer == CMP_EQ || transfer == CMP_GT;
    // FCMP publishes during classification. Carry that decision
    // directly from operand acceptance to the next issue edge.
    logic comparing;
    always_ff @(posedge clk)
        comparing <= !reset && state == IDLE && start && comparison;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (comparing == (state == CLASSIFY && comparison));
        if (comparing) assert (!result_causes[5]);
    end
`endif
    wire signaling = a_kind == SIGNALING_NAN || b_kind == SIGNALING_NAN;
    wire unordered = signaling || a_kind == QUIET_NAN || b_kind == QUIET_NAN;
    wire compare_value = !unordered && (transfer == CMP_EQ ? compare_equal : compare_greater);
    wire compare_invalid = signaling || (transfer == CMP_GT && unordered);
    // A normal binary32 result rounded toward zero needs no increment.
    // On the normalization edge the retained bits and the inexact flag
    // are already available. Cancellation, exponent boundaries and other
    // rounding modes still use the full normalization and rounding path.
    // SUM always precedes SHIFT_CARRY and holds exp_result. Check
    // the range beside the significand addition, before forwarding
    // completion to the next instruction. The sum bits remain live.
    logic sum_in_range;
    always_ff @(posedge clk)
        sum_in_range <= exp_result != 0 && exp_result < 11'd254;
    wire truncate_sum = state == SHIFT_CARRY && (sum[56] || sum[55]) && sum_in_range;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && state == SHIFT_CARRY)
        assert (sum_in_range == (exp_result != 0 && exp_result < 11'd254));
`endif
    // The exponent is available before the last product or quotient
    // bit. Compare both possible product exponents on that earlier
    // edge. A carry increments 0..253 into the normal range 1..254.
    logic base_in_range, raised_in_range;
    always_ff @(posedge clk) begin
        base_in_range <= narrow_conversion ?
                         single_exponent > 0 && single_exponent < 13'sd255 :
                         product_exponent > 0 && product_exponent < 13'sd255;
        raised_in_range <= product_exponent >= 0 && product_exponent < 13'sd254;
    end
    wire trunc_normal = !narrow_conversion && product_operation && product_result[105] ?
                        raised_in_range : base_in_range;
    wire truncate_product = (state == PRODUCT_NORMALIZE || state == DIGIT_RESULT) && trunc_normal;
    wire truncate_now = toward_zero && !result_wide && (truncate_sum || truncate_product);
    wire [7:0] trunc_exp = state == SHIFT_CARRY ?
        exp_result[7:0] + {7'b0,sum[56]} : unrounded_exponent[7:0];
    wire [22:0] trunc_fraction = state == SHIFT_CARRY ?
        (sum[56] ? sum[55:33] : sum[54:32]) : product_or_digit_sig[54:32];
    // Reduce each discarded tail before selecting the source. Product
    // bit 81 falls below the cut only when normalization shifts by one.
    wire digit_lost = digit_sticky || (|digit_value[1:0]) || (wide && |digit_value[30:2]);
    wire product_lost = (|product_result[80:0]) || (product_result[105] && product_result[81]);
    wire trunc_inexact = reciprocal_root || (state == SHIFT_CARRY ?
        ((|sum[31:0]) || (sum[56] && sum[32])) : narrow_conversion ? |a_sig[28:0] :
        product_operation ? product_lost : digit_lost);
`ifdef VERILATOR
    always @(posedge clk) if (!reset && (state == PRODUCT_NORMALIZE || state == DIGIT_RESULT)) begin
        assert (trunc_normal == (unrounded_exponent > 0 && unrounded_exponent < 13'sd255));
        assert (trunc_inexact == (reciprocal_root || |product_or_digit_sig[31:0]));
    end
`endif
    // FTRC has no rounding phase. Once the aligned magnitude is
    // registered, publish saturation, sign and invalid together.
    wire integer_done = state == INTEGER_RESULT;
    // A magnitude with bit 31 set always produces the signed limit,
    // including the exact -2^31 case. For smaller negative results, flip
    // bits above the least significant set bit of the magnitude.
    // Determine which of the low three bytes are nonzero while
    // shifting the fraction. Each byte can take any eight adjacent
    // bits from its 15-bit window, selected by the fine shift.
    logic [2:0] integer_bytes;
    wire [14:0] byte_mask = 15'h00ff << distance[2:0];
    for (genvar j = 0; j < 3; j++) begin : nonzero_byte
        always_ff @(posedge clk)
            integer_bytes[j] <= |(small_sig[24+8*j +: 15] & byte_mask);
    end
    wire [3:0] integer_below = {|integer_bytes, |integer_bytes[1:0], integer_bytes[0], 1'b0};
    wire [31:0] integer_value;
    assign integer_value[31] = negative && (integer_below[3] || (|integer_truncated[31:24]));
    for (genvar n = 0; n < 31; n++) begin : signed_truncation
        localparam int B = n/8;
        wire lower;
        if (n%8 == 0) begin : byte_boundary
            assign lower = integer_below[B];
        end else begin : within_byte
            assign lower = integer_below[B] || (|integer_truncated[n-1:8*B]);
        end
        assign integer_value[n] = integer_truncated[31] ? !negative :
                                  integer_truncated[n] ^ (negative && lower);
    end
    assign done = state == DONE || state == PACK || comparing || truncate_now || integer_done;
    // Every accepted operand clears E, including comparisons.
    assign causes[5] = result_causes[5];
    assign causes[4:0] = comparing ? {compare_invalid, 4'b0} :
                         truncate_now ? {result_causes[4:3], 2'b0, trunc_inexact} :
                         state == PACK ? {result_causes[4:3], packed_causes} : result_causes[4:0];
    assign publish_result = done && !result_causes[5];
    assign value = !publish_result ? held_value : comparing ? {63'b0, compare_value} :
                   truncate_now ? {32'b0, negative, trunc_exp, trunc_fraction} :
                   integer_done ? {32'b0, integer_value} :
                   state == PACK ? packed_payload : result_payload;
    always_ff @(posedge clk) begin
        if (publish_result)
            held_value <= value;
    end
    assign overflow_sum_sig = {sum[56:2], sum[1] || sum[0]};
    assign product_or_digit_sig = narrow_conversion ? {a_sig, 3'b0} :
                                  product_operation ? product_significand : digit_significand;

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
                narrow_conversion <= transfer == TO_SINGLE;
                product_operation <= multiply;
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
                if (comparison) normal_operands <= 1'b0;
                state <= transfer == FROM_INT ? CONVERT : CLASSIFY;
            end
            CLASSIFY: begin
                product_exponent <= $signed({2'b0, a_exponent}) + $signed({2'b0, b_exponent}) -
                                    (wide ? 13'sd1023 : 13'sd127);
                single_exponent <= $signed({2'b0, a_exponent}) - 13'sd896;
                a_class <= a_kind;
                b_class <= b_kind;
                // Register the independent magnitude comparisons before
                // selecting the operand and exponent for alignment.
                b_exponent_greater <= larger_exp;
                exponents_equal <= same_exp;
                b_fraction_greater <= larger_frac;
                // FTRC uses the ordinary fraction alignment DSPs on
                // the conversion edge. Truncate below bit 21 before
                // coarse alignment, never round the integer or jam it.
                if (transfer == TO_INT) begin
                    small_sig <= {(a_sig[52:21] >> {integer_shift[4:3], 3'b0}), 24'b0};
                    distance <= {3'b0, integer_shift[2:0]};
                    align_factor <= 8'h80 >> integer_shift[2:0];
                end
                if (comparison) begin
                    result_causes[4] <= compare_invalid;
                    state <= IDLE;
                end else
                    state <= (transfer inside {TO_INT, TO_DOUBLE, TO_SINGLE}) ? CONVERT : RESOLVE_CLASS;
            end
            RESOLVE_CLASS: begin
                // Stage the digit operands independently of exception
                // classification. Only DIGIT_TEST consumes this work.
                divisor <= b_sig;
                radicand <= a_exponent[0] ? {1'b0, a_sig, 56'b0} : {a_sig, 57'b0};
                remainder <= digit_root ? 57'b0 : b_fraction_greater ?
                             {3'b0, a_sig, 1'b0} : {4'b0, a_sig};
                digit_value <= 0;
                digits_left <= wide ? 6'd55 : (digit_root && reciprocal_root) ? 6'd30 : 6'd26;

                // Only a finite add or subtract consumes these operands.
                // Prepare them while resolving the operand classes.
                negative <= b_larger ? b_sign : a_sign;
                subtract_magnitude <= a_sign != b_sign;
                exp_result <= b_larger ? b_exponent : a_exponent;
                large_sig <= {b_larger ? b_sig : a_sig, 3'b0};
                small_sig <= {b_larger ? a_sig : b_sig, 3'b0};
                distance <= exp_distance >= 11'd56 ? 6'd56 : exp_distance[5:0];
                align_factor <= fine_factor({2'b0, exp_distance});
                // FMAC reads the old destination during CLASSIFY. Its class
                // is first consumed on the following PRODUCT edge.
                addend_class <= classify({3'b0, addend[30:23]}, 11'd255, {addend[22:0], 29'b0});
                normal_operands <= digit_root ? a_class == NORMAL && !a_sign :
                                   (transfer == ARITHMETIC && a_class == NORMAL && b_class == NORMAL);
                state <= DONE;
                if (transfer == MAC)
                    state <= PRODUCT;
                else if (a_class == SIGNALING_NAN || (!digit_root && b_class == SIGNALING_NAN)) begin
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
                    else if (a_class == NORMAL) begin
                        negative <= 0;
                        product_exponent <= $signed({2'b0, root_biased_exponent});
                        state <= DIGIT_TEST;
                    end else if (reciprocal_root && a_class == ZERO) begin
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
                    else begin
                        negative <= a_sign ^ b_sign;
                        product_exponent <= quotient_exponent;
                        state <= DIGIT_TEST;
                    end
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
                else if (multiply && !input_wide) begin
                    negative <= a_sign ^ b_sign;
                    state <= PRODUCT_NORMALIZE;
                end else
                    state <= multiply ? PRODUCT : ALIGN;
            end
            PRODUCT: begin
                negative <= a_sign ^ b_sign;
                state <= DONE;
                if (transfer != MAC)
                    state <= input_wide ? CROSS_HIGH : PRODUCT_NORMALIZE;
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
                    state <= input_wide ? CROSS_HIGH : MAC_PRODUCT;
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
                align_factor <= fine_factor(mac_distance);
                state <= ALIGN;
            end
            CONVERT: begin
                normal_operands <= transfer == FROM_INT || (transfer == TO_SINGLE && a_class == NORMAL);
                state <= DONE;
                case (transfer)
                    FROM_INT: begin
                        if (integer_source == 0)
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
                            // Only unbiased exponents 0..31 reach this arm.
                            // The top bin has no integer shift. Its low 31
                            // bits distinguish -2^31 from negative overflow.
                            result_causes[4] <= integer_shift == 0 &&
                                                (!a_sign || (|a_fraction[51:21]));
                            state <= INTEGER_RESULT;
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
            INTEGER_RESULT: state <= IDLE;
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
            CROSS_HIGH: state <= CROSS_LOW;
            CROSS_LOW: state <= HIGH;
            HIGH: state <= transfer == MAC ? MAC_PRODUCT : PRODUCT_NORMALIZE;
            DIGIT_TEST: if (!wide) begin
                digit_value <= {digit_value[52:0], narrow_digit};
                remainder <= {narrow_rest, 24'b0};
                if (digit_root)
                    radicand <= {radicand[105:0], 4'b0};
                digits_left <= digits_left - 6'd2;
                if (digits_left == 6'd2)
                    state <= reciprocal_root && digit_root ? RECIPROCAL_PREP : DIGIT_RESULT;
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
                    align_factor <= fine_factor(tiny_shift);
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
                rounded <= {rounded_high, rounded_low};
                state <= PACK;
            end
            PACK: begin
                result_causes <= {result_causes[5:3], packed_causes};
                state <= IDLE;
            end
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase

        if (truncate_now) begin
            state <= IDLE;
            result_causes <= causes;
        end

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

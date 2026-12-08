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
        IDLE, CLASSIFY, RESOLVE_CLASS, ORDER, ALIGN_COARSE, ALIGN_FINE, SUM,
        SHIFT_CARRY, NORMALIZE, ROUND, PACK, DONE,
        PRODUCT, DIAGONALS, MIDDLE, COLUMN_1, COLUMN_2, COLUMN_3,
        COLUMN_4, PRODUCT_NORMALIZE, DIVIDE_PREP, ROOT_PREP,
        DIGIT_TEST, DIGIT_NEXT, DIGIT_RESULT,
        CONVERT, COMPARE, INTEGER_FINE, INTEGER_RESULT,
        MAC_CLASSIFY, MAC_PRODUCT, MAC_ORDER, MAC_ALIGN, RECIPROCAL_PREP,
        NORMALIZE_SHIFT
    } state_t;
    state_t state;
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
    logic [62:0] compare_a, compare_b;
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
    logic [55:0] large_sig, small_sig, norm_sig, fine_shifted;
    logic [55:0] aligned_sig;
    logic [55:3] direct_round_sig, round_sig;
    logic [55:0] overflow_sum_sig, product_or_digit_sig;
    round_hint_t aligned_hint_options [0:7];
    round_hint_t aligned_hint, direct_hint, normal_hint, round_hint;
    logic [7:0] fine_jam;
    logic aligned_round, direct_round, pack_discarded;
    logic [53:0] product_a, product_b;
    (* multstyle = "dsp" *) logic [35:0] partial [0:2][0:2];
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
    logic [32:0] narrow_dividend, narrow_subtrahend, narrow_rest;
    logic [33:0] narrow_difference;
    logic narrow_digit;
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
    assign compare_equal = compare_a_sign == compare_b_sign && compare_a == compare_b;
    assign compare_greater = compare_a_sign != compare_b_sign ? !compare_a_sign :
                             compare_a_sign ? compare_a < compare_b : compare_a > compare_b;

    assign b_larger = b_exponent_greater || (exponents_equal && b_fraction_greater);
    assign exp_distance = b_larger ? b_exponent - a_exponent : a_exponent - b_exponent;
    // Bit zero holds the shifted bit plus the discarded tail. Prepare
    // the eight possible reductions in parallel with the upper shift.
    for (genvar n = 0; n < 8; n++) begin : fine_jam_options
        assign fine_jam[n] = |small_sig[n:0];
    end
    assign fine_shifted = {small_sig[55:1] >> distance[2:0], fine_jam[distance[2:0]]};

    // Classification already gives both operands two edges to reach the
    // product pipeline before any diagonal reads it. Use those edges for
    // the DSP inputs and outputs, without a shared sequencer clock enable.
    always_ff @(posedge clk) begin
        product_a <= {1'b0, a_sig};
        product_b <= {1'b0, b_sig};
    end
    for (genvar i = 0; i < 3; i++) begin : product_rows
        for (genvar j = 0; j < 3; j++) begin : product_columns
            always_ff @(posedge clk)
                partial[i][j] <= product_a[18*i +: 18] * product_b[18*j +: 18];
        end
    end
    // A canceled product cannot reach its columns. Each new product
    // overwrites the diagonal scratch on the original producer edges.
    always_ff @(posedge clk) begin
        if (state == DIAGONALS) begin
            incremented_product_exponent <= product_exponent + 13'sd1;
            diagonal_1 <= {1'b0, partial[0][1]} + {1'b0, partial[1][0]};
            diagonal_2_first <= {1'b0, partial[0][2]} + {1'b0, partial[1][1]};
            diagonal_3 <= {1'b0, partial[1][2]} + {1'b0, partial[2][1]};
        end
        if (state == MIDDLE)
            diagonal_2 <= {1'b0, diagonal_2_first} + {2'b0, partial[2][0]};
    end
    assign column_1 = {1'b0, diagonal_1} + {20'b0, partial[0][0][35:18]};
    assign column_2 = diagonal_2 + {18'b0, column_carry};
    assign column_3 = {1'b0, diagonal_3} + {18'b0, column_carry};
    assign column_4 = partial[2][2][33:0] + {14'b0, column_carry};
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
    // A binary32 reciprocal root needs at most 30 root digits. Its
    // reciprocal divisor has 23 zeros in the shared datapath. Align both
    // cases to a narrow restoring loop that can produce a digit each clock.
    assign narrow_dividend = digit_root ?
                             {remainder[30:0], radicand[109:108]} : remainder[55:23];
    assign narrow_subtrahend = digit_root ? {1'b0, digit_value[29:0], 2'b01} :
                                           {3'b0, divisor[52:23]};
    assign narrow_difference = {1'b0, narrow_dividend} - {1'b0, narrow_subtrahend};
    assign narrow_digit = !narrow_difference[33];
    assign narrow_rest = narrow_digit ? narrow_difference[32:0] : narrow_dividend;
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
    assign done = state == DONE;

    // A successful DONE exposes the payload on its original edge. An
    // unimplemented-operation exception leaves the prior value untouched.
    // Keep that visible value across IDLE and reset, including a reset on
    // the DONE edge. Reset need not qualify either wide data write.
    assign publish_result = done && !causes[5];
    assign value = publish_result ? result_payload : held_value;
    always_ff @(posedge clk) begin
        if (publish_result)
            held_value <= result_payload;
    end
    assign overflow_sum_sig = {sum[56:2], sum[1] || sum[0]};
    assign product_or_digit_sig = transfer == TO_SINGLE ? {a_sig, 3'b0} :
                                  multiply ? product_significand : digit_significand;

    // Fine alignment publishes on its original edge. SUM uses that sample
    // directly and a direct ROUND uses it instead of the normalize feedback.
    // The coarse shifter no longer sees either consumer's write mux.
    always_ff @(posedge clk) begin
        aligned_sig <= fine_shifted;
        aligned_hint <= aligned_hint_options[distance[2:0]];
        aligned_round <= state == ALIGN_FINE;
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
        if (state == NORMALIZE)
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
                causes <= 0;
                digit_root <= square_root || reciprocal_root;
                state <= CLASSIFY;
            end
            CLASSIFY: begin
                single_exponent <= $signed({2'b0, a_exponent}) - 13'sd896;
                a_class <= classify(a_exponent, input_max_exponent, a_sig[51:0]);
                b_class <= classify(b_exponent, input_max_exponent, b_sig[51:0]);
                addend_class <= classify({3'b0, addend[30:23]}, 11'd255, {addend[22:0], 29'b0});
                // Register the independent magnitude comparisons before
                // selecting the operand and exponent for alignment.
                b_exponent_greater <= b_exponent > a_exponent;
                exponents_equal <= b_exponent == a_exponent;
                b_fraction_greater <= b_sig[51:0] > a_sig[51:0];
                // FTRC only shifts normal values with unbiased exponents
                // 0 through 31. The shift below is relative to bit 21.
                integer_shift <= bias[4:0] + 5'd31 - a_exponent[4:0];
                state <= RESOLVE_CLASS;
            end
            RESOLVE_CLASS: begin
                logic emit, packed_sign;
                logic [10:0] packed_exp;
                logic a_resolve_source, b_resolve_source, nan_resolve_source;
                emit = 0;
                packed_sign = 0;
                packed_exp = 0;
                a_resolve_source = 0;
                b_resolve_source = 0;
                nan_resolve_source = 0;
                normal_operands <= digit_root ? a_class == NORMAL && !a_sign :
                                   transfer == FROM_INT || (transfer == TO_SINGLE && a_class == NORMAL) ||
                                   (transfer == ARITHMETIC && a_class == NORMAL && b_class == NORMAL);
                state <= DONE;
                if (transfer == MAC)
                    state <= MAC_CLASSIFY;
                else if (transfer != ARITHMETIC)
                    state <= CONVERT;
                else if (a_class == SIGNALING_NAN || (!digit_root && b_class == SIGNALING_NAN)) begin
                    emit = 1;
                    packed_exp = max_exponent;
                    nan_resolve_source = 1;
                    causes[4] <= 1'b1;
                end else if (a_class == QUIET_NAN || (!digit_root && b_class == QUIET_NAN)) begin
                    emit = 1;
                    packed_exp = max_exponent;
                    nan_resolve_source = 1;
                end
                else if (digit_root) begin
                    if (a_sign && a_class != ZERO) begin
                        emit = 1;
                        packed_exp = max_exponent;
                        nan_resolve_source = 1;
                        causes[4] <= 1'b1;
                    end else if (a_class == SUBNORMAL)
                        causes[5] <= 1'b1;
                    else if (a_class == NORMAL)
                        state <= ROOT_PREP;
                    else if (reciprocal_root && a_class == ZERO) begin
                        emit = 1;
                        packed_sign = a_sign;
                        packed_exp = max_exponent;
                        causes[3] <= 1'b1;
                    end else begin
                        emit = 1;
                        packed_sign = a_sign;
                        packed_exp = reciprocal_root ? 11'b0 : a_exponent;
                    end
                end else if ((!(multiply || divide) && a_class == INFINITY &&
                              b_class == INFINITY && a_sign != b_sign) ||
                             (multiply && ((a_class == INFINITY && b_class == ZERO) ||
                                           (b_class == INFINITY && a_class == ZERO))) ||
                             (divide && a_class == b_class && (a_class inside {ZERO, INFINITY}))) begin
                    emit = 1;
                    packed_exp = max_exponent;
                    nan_resolve_source = 1;
                    causes[4] <= 1'b1;
                end else if (a_class == SUBNORMAL || b_class == SUBNORMAL)
                    causes[5] <= 1'b1;
                else if (divide) begin
                    if (a_class == INFINITY) begin
                        emit = 1;
                        packed_sign = a_sign ^ b_sign;
                        packed_exp = max_exponent;
                    end
                    else if (b_class == ZERO) begin
                        emit = 1;
                        packed_sign = a_sign ^ b_sign;
                        packed_exp = max_exponent;
                        causes[3] <= 1'b1;
                    end else if (a_class == ZERO || b_class == INFINITY) begin
                        emit = 1;
                        packed_sign = a_sign ^ b_sign;
                    end
                    else
                        state <= DIVIDE_PREP;
                end else if (a_class == INFINITY || b_class == INFINITY) begin
                    emit = 1;
                    packed_sign = multiply ? a_sign ^ b_sign : a_class == INFINITY ? a_sign : b_sign;
                    packed_exp = max_exponent;
                end
                else if (multiply && (a_class == ZERO || b_class == ZERO)) begin
                    emit = 1;
                    packed_sign = a_sign ^ b_sign;
                end
                else if (a_class == ZERO && b_class == ZERO) begin
                    emit = 1;
                    packed_sign = a_sign && b_sign;
                end
                else if (a_class == ZERO) begin
                    emit = 1;
                    packed_sign = b_sign;
                    packed_exp = b_exponent;
                    b_resolve_source = 1;
                end
                else if (b_class == ZERO) begin
                    emit = 1;
                    packed_sign = a_sign;
                    packed_exp = a_exponent;
                    a_resolve_source = 1;
                end
                else
                    state <= multiply ? PRODUCT : ORDER;
                // Select the finite inputs and canonical NaN before the
                // single single/double result formatter, on this same edge.
                if (emit)
                    result_payload <= pack(packed_sign, packed_exp,
                        ({52{a_resolve_source}} & a_sig[51:0]) |
                        ({52{b_resolve_source}} & b_sig[51:0]) |
                        ({52{nan_resolve_source}} & 52'h7_ffff_ffff_ffff));
            end
            MAC_CLASSIFY: begin
                state <= DONE;
                if (a_class == SIGNALING_NAN || b_class == SIGNALING_NAN || addend_class == SIGNALING_NAN) begin
                    result_payload <= 64'h7fbf_ffff;
                    causes[4] <= 1'b1;
                end else if (a_class == QUIET_NAN || b_class == QUIET_NAN)
                    result_payload <= 64'h7fbf_ffff;
                else if (a_class == SUBNORMAL || b_class == SUBNORMAL)
                    causes[5] <= 1'b1;
                else if ((a_class == INFINITY && b_class == ZERO) ||
                         (b_class == INFINITY && a_class == ZERO)) begin
                    result_payload <= 64'h7fbf_ffff;
                    causes[4] <= 1'b1;
                end else if (addend_class == QUIET_NAN)
                    result_payload <= 64'h7fbf_ffff;
                else if (addend_class == SUBNORMAL)
                    causes[5] <= 1'b1;
                else if (a_class == INFINITY || b_class == INFINITY) begin
                    if (addend_class == INFINITY && mac_product_sign != addend[31]) begin
                        result_payload <= 64'h7fbf_ffff;
                        causes[4] <= 1'b1;
                    end else
                        result_payload <= pack(mac_product_sign, 11'd255, '0);
                end else if (addend_class == INFINITY)
                    result_payload <= {32'b0, addend};
                else if (a_class == ZERO || b_class == ZERO)
                    result_payload <= addend_class == ZERO ?
                             pack(mac_product_sign ^ addend[31], '0, '0) : {32'b0, addend};
                else
                    state <= PRODUCT;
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
                // loads the wide operands. The operands are held through
                // MAC_ALIGN and ALIGN_COARSE still consumes them as before.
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
                state <= ALIGN_COARSE;
            end
            CONVERT: begin
                state <= DONE;
                case (transfer)
                    CMP_EQ, CMP_GT: begin
                        if (a_class == SIGNALING_NAN || b_class == SIGNALING_NAN ||
                            a_class == QUIET_NAN || b_class == QUIET_NAN) begin
                            result_payload <= 0;
                            causes[4] <= transfer == CMP_GT || a_class == SIGNALING_NAN ||
                                         b_class == SIGNALING_NAN;
                        end else begin
                            compare_a <= a_class == ZERO ? 63'b0 : {a_exponent, a_sig[51:0]};
                            compare_b <= b_class == ZERO ? 63'b0 : {b_exponent, b_sig[51:0]};
                            compare_a_sign <= a_class != ZERO && a_sign;
                            compare_b_sign <= b_class != ZERO && b_sign;
                            state <= COMPARE;
                        end
                    end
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
                            causes[4] <= 1'b1;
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
                                causes[4] <= a_class == SIGNALING_NAN;
                            end
                            SUBNORMAL: causes[5] <= 1'b1;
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
            COMPARE: begin
                result_payload <= {63'b0, transfer == CMP_EQ ? compare_equal : compare_greater};
                state <= DONE;
            end
            INTEGER_FINE: begin
                integer_truncated <= integer_truncated >> integer_shift[2:0];
                state <= INTEGER_RESULT;
            end
            INTEGER_RESULT: begin
                if (integer_truncated[31] && (!negative || integer_truncated[30:0] != 0)) begin
                    result_payload <= negative ? 64'h8000_0000 : 64'h7fff_ffff;
                    causes[4] <= 1'b1;
                end else
                    result_payload <= {32'b0, negative ? -integer_truncated : integer_truncated};
                state <= DONE;
            end
            ORDER: begin
                negative <= b_larger ? b_sign : a_sign;
                subtract_magnitude <= a_sign != b_sign;
                exp_result <= b_larger ? b_exponent : a_exponent;
                large_sig <= {b_larger ? b_sig : a_sig, 3'b0};
                small_sig <= {b_larger ? a_sig : b_sig, 3'b0};
                distance <= exp_distance >= 11'd56 ? 6'd56 : exp_distance[5:0];
                state <= ALIGN_COARSE;
            end
            ALIGN_COARSE: begin
                // Iterative eight-bit shifts fold each group into sticky.
                if (distance >= 8) begin
                    small_sig <= {8'b0, small_sig[55:9], |small_sig[8:0]};
                    distance <= distance - 6'd8;
                end else
                    state <= ALIGN_FINE;
            end
            ALIGN_FINE: begin
                if (multiply || divide || transfer == TO_SINGLE)
                    state <= ROUND;
                else
                    state <= SUM;
            end
            SUM: begin
                sum <= subtract_magnitude ? {1'b0, large_sig} - {1'b0, aligned_sig} :
                                            {1'b0, large_sig} + {1'b0, aligned_sig};
                state <= SHIFT_CARRY;
            end
            PRODUCT: begin
                negative <= a_sign ^ b_sign;
                product_exponent <= $signed({2'b0, a_exponent}) + $signed({2'b0, b_exponent}) -
                                    (wide ? 13'sd1023 : 13'sd127);
                state <= DIAGONALS;
            end
            DIAGONALS: state <= MIDDLE;
            MIDDLE: state <= COLUMN_1;
            COLUMN_1: begin
                product_result[35:0] <= {column_1[17:0], partial[0][0][17:0]};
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
                digit_value <= {digit_value[53:0], narrow_digit};
                if (digit_root) begin
                    remainder <= {24'b0, narrow_rest};
                    radicand <= {radicand[107:0], 2'b0};
                end else
                    remainder <= {narrow_rest, 1'b0, 23'b0};
                digits_left <= digits_left - 1'b1;
                if (digits_left == 6'd1)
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
                    state <= ALIGN_COARSE;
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
                end else begin
                    state <= NORMALIZE;
                end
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
                norm_sig <= norm_sig << normalize_shift;
                exp_result <= exp_result - {7'b0, normalize_shift};
                state <= normalize_more ? NORMALIZE : ROUND;
            end
            ROUND: begin
                rounded <= result_wide ? wide_rounded : {29'b0, narrow_rounded};
                state <= PACK;
            end
            PACK: begin
                if (overflow_result) begin
                    result_payload <= toward_zero ? pack(negative, max_exponent - 11'd1, '1) :
                                          pack(negative, max_exponent, '0);
                    causes[2:0] <= 3'b101;
                end else if (tiny && flush_denormals) begin
                    result_payload <= pack(negative, 11'b0, 52'b0);
                    causes[1:0] <= 2'b11;
                end else begin
                    result_payload <= pack(negative, packed_exponent, packed_fraction);
                    causes[1:0] <= {tiny && pack_discarded, pack_discarded || reciprocal_root};
                end
                state <= DONE;
            end
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase

        // Aborting a state cannot make its scratch writes live. The next
        // accepted operation reloads its inputs before any scratch consumer.
        // Reset still wins on the same edge and preserves the visible status.
        if (reset) begin
            state <= IDLE;
            causes <= causes;
            normal_operands <= normal_operands;
        end
    end
endmodule

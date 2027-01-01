// One lane of the four-term SH-4 inner product, through signed accumulation.
module fes_sh4_fp_dot (
    input  logic        clk,
    input  logic        reset,
    input  logic        start,
    input  logic [1:0]  lane,
    input  logic        toward_zero,
    input  logic        flush_denormals,
    input  logic [31:0] lhs, rhs,
    output logic        ready, done, local_done,
    output logic [31:0] value,
    output logic [5:0]  causes,
    output logic        tail_request,
    output logic signed [32:0] tail_sum,
    output logic signed [9:0]  tail_exp,
    input logic         tail_offer, tail_accept, tail_zero, tail_done,
    input logic [31:0] tail_value,
    input logic [1:0]  tail_causes
);
    logic handoff, tail_pending, sum_valid, feeding, receiving;
    logic signed [9:0] align_exp, row_exp;
    // A row carries invalid, quiet NaN, positive and negative infinity.
    logic [3:0] flags_q, flags, row_flags;
    logic special_row;
    logic advance;
    logic signed [32:0] partial_sum;

    logic [31:0] a, b;
    logic [1:0] term_lane, store_lane;
    logic store_sign, product_sign, special, special_q, term_valid, product_valid;
    logic normal_pair, normalize, store_valid, row_stored;
    logic [1:0] product_lane;
    logic signed [9:0] raw_exp;
    logic normal_product, accept;
    logic a_zero, b_zero, a_inf, b_inf, invalid, quiet_nan;
    logic [23:0] a_sig, b_sig;
    (* multstyle = "dsp" *) logic [47:0] raw_product;
    logic [47:0] product;
    wire put_term = store_valid && (!normalize || product[47]);
    logic signed [9:0] product_exp, max_exp;
    // Alignment reads one term per cycle in order. Prefetch the next
    // term while consuming the registered current term. At storage of
    // lane three the first term is already available in the table.
    (* ramstyle = "MLAB, no_rw_check" *) logic [38:0] terms [0:3];
    logic [38:0] term_q;
    logic [1:0] term_prefetch;
    wire [27:0] term_sig_q = term_q[38:11];
    wire signed [9:0] term_exp_q = $signed(term_q[10:1]);
    wire term_sign_q = term_q[0];
    logic [1:0] input_term;
    logic [1:0] output_terms;
    logic [2:0] align_valid;
    logic [2:0] align_sign;
    // A one-hot multiplier shifts each half by 0..15 bits. Its high
    // and low products never overlap, so they can be combined with OR.
    logic [31:0] aligned;
    wire [9:0] align_distance = $unsigned(align_exp - term_exp_q);
    logic [15:0] align_factor;
    logic [5:0] coarse_distance;
    (* multstyle = "dsp" *) logic [30:0] fine_low, fine_high;
    wire [46:0] fine_scaled = {16'b0, fine_low} | {fine_high, 16'b0};
    logic low_window, high_window;
    logic [30:0] add_term;
    logic align_sticky;
    logic [31:0] fine;
    logic [30:0] rounded_term;
    logic signed [32:0] accum;

    assign a_zero = a[30:23] == 0 && (flush_denormals || a[22:0] == 0);
    assign b_zero = b[30:23] == 0 && (flush_denormals || b[22:0] == 0);
    assign a_inf = a[30:0] == 31'h7f80_0000;
    assign b_inf = b[30:0] == 31'h7f80_0000;
    assign invalid = (a[30:22] == 9'h1ff || b[30:22] == 9'h1ff) ||
                     (a_inf && b_zero) || (b_inf && a_zero);
    assign quiet_nan = (a[30:23] == 8'hff && !a_inf) || (b[30:23] == 8'hff && !b_inf);
    assign a_sig = {a[30:23] != 0, a[22:0]};
    assign b_sig = {b[30:23] != 0, b[22:0]};
    // Select the remaining 16-bit shift after the DSP. Distances of
    // 32 or more select neither window and discard the whole term.
    assign fine = ({32{low_window}} & fine_scaled[46:15]) |
                  ({32{high_window}} & {16'b0, fine_scaled[46:31]});
    assign align_sticky = (low_window && |fine_scaled[14:0]) ||
                          (high_window && |fine_scaled[30:0]);
    assign rounded_term = {1'b0, fine[31:2]} +
                          {30'b0, !toward_zero && fine[1] &&
                          (fine[0] || align_sticky || fine[2])};
    // Two rows can travel back-to-back. Each cell has been read
    // before the next row reaches the corresponding write port. Keep
    // the final sum and exponent stable through shared tail arbitration.
    assign tail_request = sum_valid && !tail_pending;
    assign tail_sum = accum;
    assign advance = !sum_valid || tail_accept;
    assign special_row = |row_flags;
    assign handoff = row_stored && !feeding && !sum_valid &&
                     (!special_row || (!(|align_valid) && !tail_pending));
    assign term_prefetch = handoff ? 2'd1 :
                           feeding && input_term != 3 ? input_term + 2'd1 : 2'd0;
    // Lane zero is needed only after storing the last term. An
    // unconditional speculative read of zero on the last feed can
    // collide with the next row's first write after a denormal stall.
    wire read_term = (advance && (handoff || (feeding && input_term != 3))) ||
                     (put_term && store_lane == 3);
    always_ff @(posedge clk) begin
        if (read_term)
            term_q <= terms[term_prefetch];
        if (put_term)
            terms[store_lane] <= {product[47:20], product_exp, store_sign};
    end
    assign align_exp = feeding ? row_exp : max_exp;
    // Once row two is in flight, further admission waits for drain.
    // The test for slow denormals applies to both sides of the boundary.
    assign normal_product = a[30:23] != 0 && b[30:23] != 0;
    assign special = invalid || quiet_nan || a_inf || b_inf || a_zero || b_zero;
    assign ready = (receiving || (!feeding && !row_stored && !(|align_valid) &&
                                  !sum_valid && !tail_pending)) && !normalize &&
                   !(term_valid && !normal_product && !flush_denormals) &&
                   !(product_valid && !normal_pair && !special_q);
    assign accept = start && ready;

    always_ff @(posedge clk) begin
        if (accept) begin
            a <= lhs;
            b <= rhs;
            term_lane <= lane;
        end
        raw_product <= a_sig * b_sig;
        raw_exp <= $signed({2'b0, a[30:23]}) + $signed({2'b0, b[30:23]}) -
                   10'sd126 + $signed({9'b0, a[30:23] == 0}) +
                   $signed({9'b0, b[30:23] == 0});
        normal_pair <= normal_product;
        special_q <= special;
        flags_q <= {invalid, quiet_nan,
                    (a_inf || b_inf) && !quiet_nan && !invalid && !(a[31] ^ b[31]),
                    (a_inf || b_inf) && !quiet_nan && !invalid && (a[31] ^ b[31])};
        product_lane <= term_lane;
        product_sign <= a[31] ^ b[31];
        if (product_valid) begin
            store_lane <= product_lane;
            flags <= flags_q;
            store_sign <= product_sign;
            if (special_q) begin
                product <= 0;
                product_exp <= -10'sd512;
            end else if (normal_pair && !raw_product[47]) begin
                product <= raw_product << 1;
                product_exp <= raw_exp - 10'sd1;
            end else begin
                product <= raw_product;
                product_exp <= raw_exp;
            end
        end else if (normalize && !product[47]) begin
            if (product[46:44] != 0) begin
                product <= product << 1;
                product_exp <= product_exp - 10'sd1;
            end else begin
                product <= product << 4;
                product_exp <= product_exp - 10'sd4;
            end
        end
        if (reset) begin
            term_valid <= 0;
            product_valid <= 0;
            store_valid <= 0;
            normalize <= 0;
            receiving <= 0;
            row_stored <= 0;
        end else begin
            term_valid <= accept;
            product_valid <= term_valid;
            store_valid <= product_valid || (normalize && !product[47]);
            normalize <= product_valid ? !special_q && !normal_pair : normalize && !product[47];
            if (accept)
                receiving <= lane != 3;
            if (put_term && store_lane == 3)
                row_stored <= 1;
            else if (handoff)
                row_stored <= 0;
        end
        // Classifications belong to the normalized product. The next
        // row's first write can coincide with handoff of the previous row.
        if (put_term) begin
            row_flags <= store_lane == 0 ? flags : row_flags | flags;
            if (store_lane == 0 || product_exp > max_exp) max_exp <= product_exp;
        end
    end

`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (!(normalize && (term_valid || product_valid)));
        if (handoff) assert (!store_valid || store_lane == 0);
        if (tail_done) assert (tail_pending && !tail_accept);
        if (tail_accept) assert (!tail_pending);
        if (put_term && read_term) assert (term_prefetch != store_lane);
        if (put_term && store_lane == 3)
            assert (read_term && term_prefetch == 0 && (!feeding || advance));
        if (put_term && row_stored) assert (handoff);
    end
`endif

    // A stalled row keeps both products until its successor can advance.
    // These payload registers can load on a reset edge. The validity
    // pipeline clears that edge before either result can be consumed.
    always_ff @(posedge clk) begin
        if (align_valid[0] && (!sum_valid || tail_offer)) begin
            fine_low <= aligned[15:0] * align_factor;
            fine_high <= aligned[31:16] * align_factor;
        end
    end

    // Feeding and summation run three clocks apart. Start a new sum at
    // term zero, even when it coincides with the previous tail acceptance.
    assign partial_sum = output_terms == 0 ? 33'sd0 : accum;
    // A finite tail is already registered in the shared packer.
    // Present it directly to the CPU row register. Only zero, NaN and
    // infinity use the local result. tail_pending excludes a collision.
    logic [31:0] local_value;
    logic [5:0] local_causes;
    assign done = local_done || tail_done;
    assign value = tail_done ? tail_value : local_value;
    assign causes = tail_done ? {3'b0, tail_causes, 1'b1} : local_causes;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && tail_done) assert (!local_done);
`endif
    always_ff @(posedge clk) begin
        local_done <= 0;
        if (reset) begin
            feeding <= 0;
            sum_valid <= 0;
            tail_pending <= 0;
            output_terms <= 0;
            align_valid <= 0;
        end else begin
            if (tail_done)
                tail_pending <= 0;
            if (tail_accept) begin
                sum_valid <= 0;
                if (tail_zero) begin
                    local_value <= 0;
                    local_causes <= 6'b000001;
                    local_done <= 1;
                end else
                    tail_pending <= 1;
            end
            if (handoff && special_row) begin
                local_done <= 1;
                local_causes <= 6'b000001;
                if (row_flags[3] || (!row_flags[2] && &row_flags[1:0])) begin
                    local_value <= 32'h7fbf_ffff;
                    local_causes[4] <= 1;
                end else if (row_flags[2])
                    local_value <= 32'h7fbf_ffff;
                else
                    local_value <= {row_flags[0], 31'h7f80_0000};
            end
            if (advance) begin
                aligned <= {term_sig_q, 4'b0};
                align_factor <= 16'h8000 >> align_distance[3:0];
                coarse_distance <= align_distance[9:4];
                align_sign[0] <= term_sign_q;
                align_valid <= {align_valid[1:0], feeding || (handoff && !special_row)};
                if (handoff && !special_row) begin
                    row_exp <= max_exp;
                    input_term <= 1;
                    feeding <= 1;
                end else if (feeding) begin
                    input_term <= input_term + 1'b1;
                    if (input_term == 3) begin
                        tail_exp <= row_exp;
                        feeding <= 0;
                    end
                end
                if (align_valid[0]) begin
                    low_window <= coarse_distance == 0;
                    high_window <= coarse_distance == 1;
                    align_sign[1] <= align_sign[0];
                end
                if (align_valid[1]) begin
                    add_term <= rounded_term;
                    align_sign[2] <= align_sign[1];
                end
                if (align_valid[2]) begin
                    accum <= align_sign[2] ? partial_sum - $signed({2'b0, add_term}) :
                                             partial_sum + $signed({2'b0, add_term});
                    output_terms <= output_terms + 1'b1;
                    if (&output_terms) sum_valid <= 1;
                end
            end
        end
    end
endmodule

/* verilator lint_off DECLFILENAME */
module fes_sh4_fp_dot_finish (
    input logic clk, reset, start,
    input logic toward_zero_in, flush_denormals_in,
    input logic signed [32:0] accum,
    input logic signed [9:0] max_exp,
    output logic ready, zero, done, pack_valid,
    output logic [31:0] value,
    output logic [1:0] causes
);
    logic busy, toward_zero, flush_denormals, negative;
    logic q_negative, q_zero_round, q_flush, q_loss;
    logic signed [9:0] result_exp, normalized_exp, rounded_exp, packed_exp;
    logic [31:0] magnitude;
    logic [29:0] normalized;
    logic [24:0] rounded_value;
    logic carry, tiny;
    logic [22:0] fraction;

    // Accept the second row on the rounding edge of the first. Only
    // extreme underflow and cancellation require further shifts.
    wire finish = result_exp >= 1 && (result_exp <= 2 || |magnitude[31:28]);
    assign ready = !busy || finish;
    assign done = !reset && pack_valid;
    assign zero = accum == 0;
    assign carry = rounded_value[24];
    assign tiny = rounded_exp == 1 && !(carry || rounded_value[23]);
    assign packed_exp = tiny ? 10'sd0 : rounded_exp + $signed({9'b0, carry});
    assign fraction = carry ? rounded_value[23:1] : rounded_value[22:0];
    always_comb begin
        causes = 0;
        if (packed_exp >= 255) begin
            value = {q_negative, q_zero_round ? 31'h7f7f_ffff : 31'h7f80_0000};
            causes[1] = 1;
        end else begin
            value = {q_negative, packed_exp[7:0], tiny && q_flush ? 23'b0 : fraction};
            causes[0] = tiny && (q_flush || q_loss);
        end
    end

    // A row of four products can carry by at most two places. Fold
    // both carries, or one cancellation shift, into the rounding edge.
    always_comb begin
        if (magnitude[31]) begin
            normalized = {magnitude[31:3], |magnitude[2:0]};
            normalized_exp = result_exp + 10'sd2;
        end else if (magnitude[30]) begin
            normalized = {magnitude[30:2], |magnitude[1:0]};
            normalized_exp = result_exp + 10'sd1;
        end else if (magnitude[29] || result_exp == 1) begin
            normalized = magnitude[29:0];
            normalized_exp = result_exp;
        end else begin
            normalized = {magnitude[28:0], 1'b0};
            normalized_exp = result_exp - 10'sd1;
        end
    end
    always_ff @(posedge clk) begin
        pack_valid <= !reset && busy && finish;
        q_negative <= negative;
        q_zero_round <= toward_zero;
        q_flush <= flush_denormals;
        q_loss <= |normalized[5:0];
        rounded_exp <= normalized_exp;
        rounded_value <= {1'b0, normalized[29:6]} +
            {24'b0, !toward_zero && normalized[5] && ((|normalized[4:0]) || normalized[6])};
        if (reset) busy <= 0;
        else if (ready) begin
            busy <= start && !zero;
            toward_zero <= toward_zero_in;
            flush_denormals <= flush_denormals_in;
            result_exp <= max_exp;
            magnitude <= accum[32] ? -accum[31:0] : accum[31:0];
            negative <= accum[32];
        end else if (result_exp < -10'sd30) begin
            result_exp <= 1;
            magnitude <= 1;
        end else if (result_exp < -10'sd7) begin
            result_exp <= result_exp + 10'sd8;
            magnitude <= {8'b0, magnitude[31:9], |magnitude[8:0]};
        end else if (result_exp < 1) begin
            result_exp <= result_exp + 10'sd1;
            magnitude <= {1'b0, magnitude[31:2], |magnitude[1:0]};
        end else if (magnitude[27:26] == 0 && result_exp > 4) begin
            magnitude <= magnitude << 4;
            result_exp <= result_exp - 10'sd4;
        end else begin
            magnitude <= magnitude << 2;
            result_exp <= result_exp - 10'sd2;
        end
    end
endmodule

module fes_sh4_fp_dot_pair (
    input logic clk, reset, toward_zero, flush_denormals,
    input logic [1:0] start,
    input logic [1:0] lane,
    input logic [1:0][31:0] lhs, rhs,
    output logic [1:0] ready, done, presented,
    output logic [1:0][31:0] value,
    output logic [1:0][5:0] causes
);
    logic [1:0] req, offer, accept;
    logic pack_valid;
    logic [1:0][32:0] sum;
    logic [1:0][9:0] exp;
    logic choose, owner, pack_owner, fin_ready, zero, fin_done;
    logic [31:0] fin_value;
    logic [1:0] fin_causes;
    // Fixed tie break only when both completed finite sums are presented.
    // The losing lane holds its unmodified accumulator until acceptance.
    assign choose = !req[0];
    assign offer[0] = req[0] && fin_ready;
    assign offer[1] = req[1] && !req[0] && fin_ready;
    assign accept = offer & {2{!reset}};
    always_ff @(posedge clk)
        if (reset) owner <= 0;
        else if (|accept) owner <= choose;
    always_ff @(posedge clk) pack_owner <= owner;
    fes_sh4_fp_dot_finish finish_unit (
        .clk,.reset,.start(|accept),.toward_zero_in(toward_zero),.flush_denormals_in(flush_denormals),
        .accum($signed(sum[choose])),.max_exp($signed(exp[choose])),
        .ready(fin_ready),.zero,.done(fin_done),.pack_valid,.value(fin_value),.causes(fin_causes)
    );
    for (genvar n=0;n<2;n++) begin : worker
        // The pack register and its owner change on the same edge.
        // Decode can inspect these registered offers before reset
        // qualifies the reply. Only done can publish a row.
        logic local_done;
        assign presented[n] = local_done || (pack_valid && (pack_owner == 1'(n)));
        fes_sh4_fp_dot head_unit (
            .clk,.reset,.start(start[n]),.lane,.toward_zero,.flush_denormals,.lhs(lhs[n]),.rhs(rhs[n]),
            .ready(ready[n]),.done(done[n]),.local_done,.value(value[n]),.causes(causes[n]),
            .tail_request(req[n]),.tail_sum(sum[n]),.tail_exp(exp[n]),
            .tail_offer(offer[n]),.tail_accept(accept[n]),
            .tail_zero(zero),.tail_done(fin_done && (pack_owner == 1'(n))),.tail_value(fin_value),.tail_causes(fin_causes)
        );
    end
endmodule
/* verilator lint_on DECLFILENAME */

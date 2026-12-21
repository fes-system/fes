// One lane of the four-term SH-4 inner product, through signed accumulation.
module fes_sh4_fp_dot (
    input  logic        clk,
    input  logic        reset,
    input  logic        start,
    input  logic [1:0]  lane,
    input  logic        toward_zero,
    input  logic        flush_denormals,
    input  logic [31:0] lhs, rhs,
    output logic        ready, done,
    output logic [31:0] value,
    output logic [5:0]  causes,
    output logic        tail_request,
    output logic signed [32:0] tail_sum,
    output logic signed [9:0]  tail_exp,
    input logic         tail_accept, tail_zero, tail_done,
    input logic [31:0] tail_value,
    input logic [1:0]  tail_causes
);
    typedef enum logic [2:0] {
        IDLE, CLASSIFY, CAPTURE_PRODUCT, PRODUCT_NORMALIZE, STORE, CHECK
    } state_t;
    typedef enum logic [2:0] {AVAILABLE, ALIGN_TERMS, ABSOLUTE, TAIL_WAIT, DONE} finish_t;
    state_t state;
    finish_t finish;
    logic handoff;
    logic signed [9:0] align_exp;

    logic [31:0] a, b;
    logic [1:0] term_lane, store_lane;
    logic store_sign, store_overlap, normal_pair;
    logic normal_product, accept;
    logic a_zero, b_zero, a_inf, b_inf, invalid, quiet_nan;
    logic seen_invalid, seen_nan, seen_pos_inf, seen_neg_inf;
    logic [23:0] a_sig, b_sig;
    (* multstyle = "dsp" *) logic [47:0] raw_product;
    logic [47:0] product;
    logic signed [9:0] product_exp, max_exp;
    // Alignment reads one term per cycle in order. Prefetch the next
    // term while consuming the registered current term. At STORE of
    // lane three the first term is already available in the table.
    (* ramstyle = "MLAB, no_rw_check" *) logic [38:0] terms [0:3];
    logic [38:0] term_q;
    logic [1:0] term_prefetch;
    wire [27:0] term_sig_q = term_q[38:11];
    wire signed [9:0] term_exp_q = $signed(term_q[10:1]);
    wire term_sign_q = term_q[0];
    logic [2:0] input_term;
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
    assign done = finish == DONE;
    assign tail_request = finish == ABSOLUTE;
    assign tail_sum = accum;
    assign handoff = state == CHECK && finish == AVAILABLE;
    assign term_prefetch = handoff ? 2'd1 :
                           (finish == ALIGN_TERMS && !input_term[2] && input_term[1:0] != 2'd3) ?
                           input_term[1:0] + 2'd1 : 2'd0;
    always_ff @(posedge clk) begin
        term_q <= terms[term_prefetch];
        if (state == STORE || store_overlap)
            terms[store_lane] <= {product[47:20], product_exp, store_sign};
    end
    // Only the first term uses max_exp. It is captured on the
    // AVAILABLE edge that hands off a row, before tail_exp updates.
    assign align_exp = finish == AVAILABLE ? max_exp : tail_exp;
    // Once a normal product is registered the input can accept the next
    // term. Its CLASSIFY overlaps storage of the previous product.
    assign ready = state == IDLE || (term_lane != 3 &&
                   (state == STORE || (state == CAPTURE_PRODUCT && normal_pair)));
    assign accept = start && ready;
    assign normal_product = a[30:23] != 0 && b[30:23] != 0;

    always_ff @(posedge clk) begin
        // An accepted launch always overwrites both operands before
        // CLASSIFY. Reset cancels the state, not this unread scratch.
        if (accept) begin
            a <= lhs;
            b <= rhs;
            term_lane <= lane;
        end
        // CAPTURE_PRODUCT sees the DSP result from the preceding CLASSIFY
        // cycle. The registered operands only change on accept, and special
        // cases bypass capture. Keep CLASSIFY off the DSP clock enable so it
        // does not drive both a DSP enable and the exception flag clears.
        raw_product <= a_sig * b_sig;

        // Reset discards the row through the sequencer. The CPU restarts
        // at lane zero and overwrites all four terms before CHECK.
        normal_pair <= normal_product;
        store_lane <= term_lane;
        store_sign <= a[31] ^ b[31];
        store_overlap <= !reset && state == CAPTURE_PRODUCT && accept;

    end

    always_ff @(posedge clk) begin
        if ((state == STORE || store_overlap) && product_exp > max_exp)
            max_exp <= product_exp;
        if (reset)
            state <= IDLE;
        else case (state)
            IDLE: if (accept) begin
                if (lane == 0) begin
                    seen_invalid <= 0;
                    seen_nan <= 0;
                    seen_pos_inf <= 0;
                    seen_neg_inf <= 0;
                    max_exp <= -10'sd512;
                end
                state <= CLASSIFY;
            end
            CLASSIFY: begin
                if (invalid || quiet_nan || a_inf || b_inf || a_zero || b_zero) begin
                    seen_invalid <= seen_invalid || invalid;
                    seen_nan <= seen_nan || quiet_nan;
                    if ((a_inf || b_inf) && !quiet_nan && !invalid) begin
                        seen_pos_inf <= seen_pos_inf || !(a[31] ^ b[31]);
                        seen_neg_inf <= seen_neg_inf || (a[31] ^ b[31]);
                    end
                    product <= 0;
                    product_exp <= -10'sd512;
                    state <= STORE;
                end else begin
                    product_exp <= $signed({2'b0, a[30:23]}) + $signed({2'b0, b[30:23]}) -
                                   10'sd126 + $signed({9'b0, a[30:23] == 0}) +
                                   $signed({9'b0, b[30:23] == 0});
                    state <= CAPTURE_PRODUCT;
                end
            end
            CAPTURE_PRODUCT: begin
                // A finite product of two normalized significands
                // has its top bit in position 46 or 47.
                if (normal_pair) begin
                    product <= raw_product[47] ? raw_product : raw_product << 1;
                    if (!raw_product[47]) product_exp <= product_exp - 10'sd1;
                    state <= accept ? CLASSIFY : STORE;
                end else begin
                    product <= raw_product;
                    state <= PRODUCT_NORMALIZE;
                end
            end
            PRODUCT_NORMALIZE: begin
                if (product[47])
                    state <= STORE;
                else if (product[46:44] != 0) begin
                    product <= product << 1;
                    product_exp <= product_exp - 10'sd1;
                end else begin
                    product <= product << 4;
                    product_exp <= product_exp - 10'sd4;
                end
            end
            STORE: begin
                if (term_lane == 3)
                    state <= CHECK;
                else
                    state <= accept ? CLASSIFY : IDLE;
            end
            CHECK: if (handoff) state <= IDLE;
            default: state <= IDLE;
        endcase
    end

    // CHECK hands off a complete row. Alignment consumes term zero
    // immediately and the remaining terms on the next three edges.
    // The following row writes those slots in order at most once every
    // two clocks. It cannot replace a term before alignment reads it.
    always_ff @(posedge clk) begin
        // Capture both DSP operands together. Only valid terms are used,
        // and a zero significand stays zero at every shift distance.
        aligned <= {term_sig_q, 4'b0};
        align_factor <= 16'h8000 >> align_distance[3:0];
        coarse_distance <= align_distance[9:4];
        if (handoff || (finish == ALIGN_TERMS && !input_term[2])) begin
            align_sign[0] <= term_sign_q;
            input_term <= handoff ? 3'd1 : input_term + 1'b1;
        end
        if (reset)
            finish <= AVAILABLE;
        else case (finish)
            AVAILABLE: if (handoff) begin
                tail_exp <= max_exp;
                causes <= 6'b000001; // Approximate vector instructions report inexact.
                finish <= DONE;
                if (seen_invalid || (!seen_nan && seen_neg_inf && seen_pos_inf)) begin
                    value <= 32'h7fbf_ffff;
                    causes[4] <= 1;
                end else if (seen_nan)
                    value <= 32'h7fbf_ffff;
                else if (seen_pos_inf || seen_neg_inf)
                    value <= {seen_neg_inf, 31'h7f80_0000};
                else begin
                    output_terms <= 0;
                    align_valid <= 3'b001;
                    accum <= 0;
                    finish <= ALIGN_TERMS;
                end
            end
            // Feed the four stored terms through the same coarse and
            // fine shifts in order. The accumulator receives one rounded
            // value per cycle after the alignment pipeline fills.
            ALIGN_TERMS: begin
                align_valid <= {align_valid[1:0], !input_term[2]};
                if (align_valid[0]) begin
                    fine_low <= aligned[15:0] * align_factor;
                    fine_high <= aligned[31:16] * align_factor;
                    low_window <= coarse_distance == 0;
                    high_window <= coarse_distance == 1;
                    align_sign[1] <= align_sign[0];
                end
                if (align_valid[1]) begin
                    add_term <= rounded_term;
                    align_sign[2] <= align_sign[1];
                end
                if (align_valid[2]) begin
                    accum <= align_sign[2] ? accum - $signed({2'b0, add_term}) :
                                             accum + $signed({2'b0, add_term});
                    output_terms <= output_terms + 1'b1;
                    if (&output_terms) finish <= ABSOLUTE;
                end
            end
            ABSOLUTE: if (tail_accept) begin
                if (tail_zero) begin
                    value <= 0;
                    finish <= DONE;
                end else
                    finish <= TAIL_WAIT;
            end
            TAIL_WAIT: if (tail_done) begin
                value <= tail_value;
                causes[2:1] <= tail_causes;
                finish <= DONE;
            end
            DONE: finish <= AVAILABLE;
            default: finish <= AVAILABLE;
        endcase
    end
endmodule
// Shared terminal arithmetic for the two dot lanes in this compilation unit.
/* verilator lint_off DECLFILENAME */
module fes_sh4_fp_dot_finish (
    input logic clk, reset, start,
    input logic toward_zero_in, flush_denormals_in,
    input logic signed [32:0] accum,
    input logic signed [9:0] max_exp,
    output logic ready, zero, done,
    output logic [31:0] value,
    output logic [1:0] causes
);
    typedef enum logic [1:0] {IDLE, NORMALIZE, PACK} state_t;
    state_t state;
    logic toward_zero, flush_denormals;
    logic signed [9:0] result_exp, packed_exp;
    logic [31:0] magnitude;
    logic negative, carry, tiny;
    logic [24:0] rounded_value;
    logic [22:0] fraction;
    assign ready = state == IDLE || state == PACK;
    assign done = !reset && state == PACK;
    assign zero = accum == 0;
    assign carry = rounded_value[24];
    assign tiny = result_exp == 1 && !(carry || rounded_value[23]);
    assign packed_exp = tiny ? 10'sd0 : result_exp + $signed({9'b0, carry});
    assign fraction = carry ? rounded_value[23:1] : rounded_value[22:0];
    always_comb begin
        causes = 0;
        if (packed_exp >= 255) begin
            value = {negative, toward_zero ? 31'h7f7f_ffff : 31'h7f80_0000};
            causes[1] = 1;
        end else begin
            value = {negative, packed_exp[7:0], tiny && flush_denormals ? 23'b0 : fraction};
            causes[0] = tiny && (flush_denormals || (|magnitude[5:0]));
        end
    end
    always_ff @(posedge clk) begin
        if (reset) state <= IDLE;
        else if (start && ready) begin
            toward_zero <= toward_zero_in;
            flush_denormals <= flush_denormals_in;
            result_exp <= max_exp;
            magnitude <= accum[32] ? -accum[31:0] : accum[31:0];
            negative <= accum[32];
            state <= zero ? IDLE : NORMALIZE;
        end else case (state)
            NORMALIZE: begin
                if (result_exp < -10'sd30) begin
                    result_exp <= 1;
                    magnitude <= 1;
                end else if (result_exp < -10'sd7) begin
                    result_exp <= result_exp + 10'sd8;
                    magnitude <= {8'b0, magnitude[31:9], |magnitude[8:0]};
                end else if (result_exp < 1 || magnitude[31:30] != 0) begin
                    result_exp <= result_exp + 10'sd1;
                    magnitude <= {1'b0, magnitude[31:2], |magnitude[1:0]};
                end else if (!magnitude[29] && result_exp > 1) begin
                    magnitude <= magnitude << 1;
                    result_exp <= result_exp - 10'sd1;
                end else
                    state <= PACK;
                // Only the last normalization sample reaches PACK.
                rounded_value <= {1'b0, magnitude[29:6]} +
                                 {24'b0, !toward_zero && magnitude[5] && ((|magnitude[4:0]) || magnitude[6])};
            end
            PACK: state <= IDLE;
            default: state <= IDLE;
        endcase
    end
endmodule

module fes_sh4_fp_dot_pair (
    input logic clk, reset, toward_zero, flush_denormals,
    input logic [1:0] start,
    input logic [1:0] lane,
    input logic [1:0][31:0] lhs, rhs,
    output logic [1:0] ready, done,
    output logic [1:0][31:0] value,
    output logic [1:0][5:0] causes
);
    logic [1:0] req, accept;
    logic [1:0][32:0] sum;
    logic [1:0][9:0] exp;
    logic choose, owner, fin_ready, zero, fin_done;
    logic [31:0] fin_value;
    logic [1:0] fin_causes;
    // Fixed tie break only when both completed finite sums are presented.
    // The losing lane holds its unmodified accumulator until acceptance.
    assign choose = !req[0];
    assign accept[0] = !reset && req[0] && fin_ready;
    assign accept[1] = !reset && req[1] && !req[0] && fin_ready;
    always_ff @(posedge clk)
        if (reset) owner <= 0;
        else if (|accept) owner <= choose;
    fes_sh4_fp_dot_finish finish_unit (
        .clk,.reset,.start(|accept),.toward_zero_in(toward_zero),.flush_denormals_in(flush_denormals),
        .accum($signed(sum[choose])),.max_exp($signed(exp[choose])),
        .ready(fin_ready),.zero,.done(fin_done),.value(fin_value),.causes(fin_causes)
    );
    for (genvar n=0;n<2;n++) begin : worker
        fes_sh4_fp_dot head_unit (
            .clk,.reset,.start(start[n]),.lane,.toward_zero,.flush_denormals,.lhs(lhs[n]),.rhs(rhs[n]),
            .ready(ready[n]),.done(done[n]),.value(value[n]),.causes(causes[n]),
            .tail_request(req[n]),.tail_sum(sum[n]),.tail_exp(exp[n]),.tail_accept(accept[n]),
            .tail_zero(zero),.tail_done(fin_done && (owner == 1'(n))),.tail_value(fin_value),.tail_causes(fin_causes)
        );
    end
endmodule
/* verilator lint_on DECLFILENAME */

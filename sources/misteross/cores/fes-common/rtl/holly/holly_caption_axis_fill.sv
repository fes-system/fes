module holly_caption_axis_fill #(parameter bit ENABLE_EXACT_VQ=0) (
    input logic clk, reset, cancel, context_valid,
    output logic cancel_ack, context_ready,
    input logic context_word_valid,
    output logic context_word_ready,
    input logic [31:0] context_word,
    input logic [4:0] tile,
    input logic [3:0] size_log,
    input logic repeat32,
    output logic word_valid,
    input logic word_ready,
    output wire [9:0] word,
    output logic [4:0] word_index,
    output logic done_valid, done_ok,
    input logic done_ready,
    output logic request_valid,
    input logic request_ready,
    output logic [2:0] request_op,
    output logic [31:0] request_lhs, request_rhs,
    input logic result_valid,
    output logic result_ready,
    input logic result_declined,
    input logic [31:0] result_value
);
    typedef enum logic [3:0] {IDLE, LOAD_BASE, LOAD_SLOPE, LOAD_Q, CHECK,
                               ALIGN_LOAD, ALIGN_SHIFT, ALIGN_SAVE, HANDOFF, COLLECT, REPORT} state_t;
    typedef enum logic [1:0] {BASE_APPLY, TILE_APPLY, STEP_APPLY} align_t;
    state_t state;
    align_t align;
    // The slope bits live here only during setup. Reciprocal is accepted
    // after stride alignment and remains immutable through all row words.
    logic [31:0] q;
    logic decline_alignment;
    logic repeat32_q;
    logic [4:0] tile_q;
    logic [3:0] size_q, a_gap;
    logic [2:0] b_gap;
    logic [7:0] emin_q;
    // The initial residue holds raw base. The stride doubles as the only
    // signed alignment shift register, then holds the signed DDA step.
    logic signed [39:0] residue,stride;
    (* multstyle = "dsp" *) wire signed [29:0] seed;
    logic [3:0] shift_left;
    wire active=!reset&&!cancel;
    wire take_eval;
    wire [7:0] be=residue[30:23], se=q[30:23];
    wire bz=residue[30:0]==0, sz=q[30:0]==0;
    wire signed [8:0] diff=$signed({1'b0,be})-$signed({1'b0,se});
    wire [7:0] em=bz ? (sz ? 8'd127 : se) : (sz || diff[8] ? be : se);
    wire legal=(bz || (be>=63 && be<=143)) && (sz || (se>=63 && se<=143)) &&
               (bz || sz || (diff>=-9'sd4 && diff<=9'sd14));
    wire aligning_a=align==BASE_APPLY;
    wire aligning_tile=align==TILE_APPLY;
    // A unit scale stages the base and slope through the tile-offset
    // multiplier too. The implicit bit is ignored for either signed zero.
    wire [23:0] magnitude = {1'b1,aligning_a ? residue[22:0] : q[22:0]};
    wire zero = aligning_a ? bz : sz;
    wire [4:0] scale = zero ? 5'd0 : aligning_tile ? tile_q : 5'd1;
    wire negative = aligning_a ? residue[31] : q[31];
    wire signed [5:0] factor = negative ? -$signed({1'b0,scale}) : $signed({1'b0,scale});
    assign seed=$signed({1'b0,magnitude}) * factor;

    // Alignment sign is folded into the multiplier's six-bit scale,
    // keeping the same signed addition for initial offset and DDA steps.
    wire signed [39:0] advanced=residue+stride;

    logic eval_ready,eval_valid,eval_declined;
    wire [31:0] projected;
    wire [31:0] unused_affine;
    holly_dyadic_pixel_eval #(.CAPTURE_RECIP(1'b0)) eval (
        .clk,.reset,.cancel,.in_valid(active && state==HANDOFF),.in_ready(eval_ready),
        .accumulator(residue),.emin(emin_q),.reciprocal(q),
        .out_valid(eval_valid),.out_ready(take_eval),
        .out_declined(eval_declined),.affine(unused_affine),.projected,
        .request_valid,.request_ready,.request_op,.request_lhs,.request_rhs,
        .result_valid,.result_ready,.result_declined,.result_value);
    wire finite,clamp_valid;
    wire [9:0] clamp_word;
    holly_fp32_point_index #(.CLAMP_ONLY(1'b1)) clamp_index (
        .projected,.size_log(size_q),.clamp_to_edge(1'b1),
        .finite,.valid(clamp_valid),.index(clamp_word));
    if(ENABLE_EXACT_VQ) begin : repeat_for_vq_u
        wire [4:0] wrap_word;
        holly_fp32_pot_repeat32 wrap32 (.projected,.index(wrap_word));
        assign word=repeat32_q ? {5'd0,wrap_word} : clamp_word;
    end else begin : clamp_for_linear
        assign word=clamp_word;
    end
    wire good=!eval_declined && finite && clamp_valid && (!repeat32_q || size_q==5);
    assign take_eval=active && state==COLLECT && (!good || word_ready);
    assign context_ready=active && state==IDLE;
    assign context_word_ready=active && (state==LOAD_BASE || state==LOAD_SLOPE || state==LOAD_Q);
    assign word_valid=active && state==COLLECT && eval_valid && good;
    assign done_valid=active && state==REPORT;
    // The parent cancels the borrowed arithmetic on the same edge.
    always_ff @(posedge clk) begin
        cancel_ack<=!reset && cancel;
        if(!active) begin state<=IDLE; done_ok<=0; end
        else case(state)
            IDLE: if(context_valid) begin
                tile_q<=tile; size_q<=size_log; repeat32_q<=ENABLE_EXACT_VQ && repeat32;
                done_ok<=0; state<=LOAD_BASE;
            end
            LOAD_BASE: if(context_word_valid) begin
                residue<={8'd0,context_word}; state<=LOAD_SLOPE;
            end
            LOAD_SLOPE: if(context_word_valid) begin
                q<=context_word; state<=CHECK;
            end
            CHECK: begin
                // Consume even a declined row's third word: the owner
                // transfers ownership from GIVE_Q to STREAM on that edge.
                decline_alignment<=!legal;
                if(legal) begin
                    emin_q<=em;
                    a_gap<=bz || sz || diff[8] ? 4'd0 : diff[3:0];
                    b_gap<=bz || sz || !diff[8] ? 3'd0 : -diff[2:0];
                    word_index<=0; align<=BASE_APPLY; state<=ALIGN_LOAD;
                end else state<=LOAD_Q;
            end
            LOAD_Q: if(context_word_valid) begin
                q<=context_word;
                if(decline_alignment || size_q<3 || size_q>10 ||
                   context_word[31] || context_word[30:23]==0 || context_word[30:23]==255)
                    state<=REPORT;
                else state<=HANDOFF;
            end
            ALIGN_LOAD: begin
                stride<={{10{seed[29]}},seed};
                if(aligning_a) residue<=0;
                shift_left<=aligning_a ? a_gap : {1'b0,b_gap}+(aligning_tile ? 4'd5 : 4'd0);
                state<=ALIGN_SHIFT;
            end
            ALIGN_SHIFT: if(shift_left==0) state<=ALIGN_SAVE;
                         else begin stride<=stride<<1; shift_left<=shift_left-1'b1; end
            ALIGN_SAVE: begin
                if(align==STEP_APPLY) state<=LOAD_Q;
                else begin
                    residue<=advanced;
                    align<=aligning_a ? TILE_APPLY : STEP_APPLY;
                    state<=ALIGN_LOAD;
                end
            end
            HANDOFF: if(eval_ready) state<=COLLECT;
            COLLECT: if(eval_valid && take_eval) begin
                if(!good) state<=REPORT;
                else if(&word_index) begin done_ok<=1; state<=REPORT; end
                else begin residue<=advanced; word_index<=word_index+1'b1; state<=HANDOFF; end
            end
            REPORT: if(done_ready) state<=IDLE;
            default: state<=IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset||cancel)
        word_valid && !word_ready |=> word_valid && $stable({word_index,word}));
    assert property (@(posedge clk) disable iff(reset||cancel)
        done_valid && !done_ready |=> done_valid && $stable(done_ok));
    assert property (@(posedge clk) !(word_valid && done_valid));
`endif
endmodule

// Exact normalized U repeat for a 32-wide POT point texture. Mesa's POT
// path floors the signed scaled coordinate before masking; in particular a
// small negative coordinate must return 31, not RN32(1-fract) -> 0.
module holly_fp32_pot_repeat32 (
    input logic [31:0] projected,
    output logic [4:0] index
);
    wire [7:0] exponent=projected[30:23];
    wire [23:0] magnitude={exponent!=0,projected[22:0]};
    wire [4:0] right_shift=5'(8'd145-exponent);
    wire [4:0] left_shift=5'(exponent-8'd145);
    logic [4:0] whole;
    logic fraction;
    always_comb begin
        whole=0; fraction=0;
        if(exponent<8'd122) fraction=|magnitude;
        else if(exponent<8'd145) begin
            whole=5'(magnitude>>right_shift);
            fraction=|(magnitude & (24'hff_ffff >> (5'd24-right_shift)));
        end else if(exponent<8'd150) whole=magnitude[4:0]<<left_shift;
        // Negative floor rounds down once when any magnitude fraction was lost.
        index=projected[31] ? (5'd0-whole-5'(fraction)) : whole;
    end
endmodule

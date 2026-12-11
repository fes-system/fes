// One open cache visit. The lazy scheduler and one-axis producer reuse the
// same arithmetic, with no transfer of unresolved operation ownership.
module holly_caption_fill_owner #(parameter bit ENABLE_EXACT_VQ=0) (
    input logic clk, reset, close_visit,
    input logic begin_valid,
    output logic begin_ready,
    input logic [1:0] anchor_hi,
    input logic exact_vq,repeat_vq_u,
    input logic replay_ready, replay_valid,
    output logic replay_start, replay_active, replay_word_ready,
    input logic [31:0] replay_word,
    input logic fill_cancel,
    output logic fill_cancel_ack,
    input logic fill_request_valid,
    output logic fill_request_ready,
    input logic fill_axis,fill_anchor,
    input logic [4:0] fill_tile,
    input logic [2:0] fill_size,
    output logic fill_word_valid,
    input logic fill_word_ready,
    output wire [9:0] fill_word,
    output logic fill_finish_valid,fill_finish_ok,
    input logic fill_finish_ready,
    output logic arithmetic_cancel,
    output logic request_valid,
    input logic request_ready,
    output logic [2:0] request_op,
    output logic [31:0] request_lhs, request_rhs,
    input logic result_valid,
    output logic result_ready,
    input logic result_declined,
    input logic [31:0] result_value
);
    typedef enum logic [3:0] {IDLE, COEFF, WAIT_COEFF, LAUNCH, GIVE_BASE, GIVE_SLOPE, GIVE_Q, STREAM, FAILED} state_t;
    state_t state;
    logic c_ready,c_valid,c_ok, a_ready,a_done,a_ok;
    logic a_word_ready;
    logic [31:0] coeff_data;
    wire give_coeff=active && (state==GIVE_BASE || state==GIVE_SLOPE || state==GIVE_Q);
    wire coeff_read=active && ((state==LAUNCH && a_ready) ||
                              ((state==GIVE_BASE || state==GIVE_SLOPE) && a_word_ready));
    wire [3:0] coeff_addr=state==LAUNCH ? {3'b0,axis_q} :
                          state==GIVE_BASE ? {3'b110,axis_q} : 4'd8;
    logic axis_q;
    logic [1:0] anchor_q;
    logic [4:0] tile_q;
    logic [3:0] size_q;
    logic c_req,c_want,a_req,a_want,a_cancel_ack;
    logic [2:0] c_op,a_op;
    logic [31:0] c_lhs,c_rhs,a_lhs,a_rhs;
    wire owns_coeff=state==COEFF || state==WAIT_COEFF;
    wire owns_axis=state==STREAM;
    wire active=!(reset || close_visit || fill_cancel);
    wire request_anchor_bad=fill_anchor!=anchor_q[fill_axis];
    assign arithmetic_cancel=!active;
    assign request_valid=active && ((owns_axis && a_req)||(owns_coeff && c_req));
    assign request_op=owns_axis ? a_op : c_op;
    assign request_lhs=owns_axis ? a_lhs : c_lhs;
    assign request_rhs=owns_axis ? a_rhs : c_rhs;
    assign result_ready=active && ((owns_axis && a_want)||(owns_coeff && c_want));
    assign fill_request_ready=active && state==IDLE && (c_ready || c_valid);
    assign fill_finish_valid=active && (state==FAILED || (owns_axis && a_done));
    assign fill_finish_ok=owns_axis && a_ok;
    holly_caption_lazy_coeff #(.ENABLE_EXACT_VQ(ENABLE_EXACT_VQ)) coeff (
        .clk,.reset,.cancel(fill_cancel),.close_visit,.begin_valid,.begin_ready,.anchor_hi(anchor_q),.exact_vq,
        .replay_ready,.replay_valid,.replay_start,.replay_active,.replay_word_ready,.replay_word,.compute_valid(state==COEFF),.compute_ready(c_ready),
        .coeff_valid(c_valid),.coeff_ok(c_ok),.coeff_read,.coeff_addr,.coeff_data,
        .request_valid(c_req),.request_ready(request_ready&&owns_coeff),
        .request_op(c_op),.request_lhs(c_lhs),.request_rhs(c_rhs),
        .result_valid(result_valid&&owns_coeff),.result_ready(c_want),.result_declined,.result_value);
    holly_caption_axis_fill #(.ENABLE_EXACT_VQ(ENABLE_EXACT_VQ)) row (
        .clk,.reset,.cancel(fill_cancel||close_visit),.cancel_ack(a_cancel_ack),
        .context_valid(active && state==LAUNCH),.context_ready(a_ready),
        .context_word_valid(give_coeff),.context_word_ready(a_word_ready),.context_word(coeff_data),
        .tile(tile_q),.size_log(size_q),.repeat32(repeat_vq_u && !axis_q),
        .word_valid(fill_word_valid),.word_ready(fill_word_ready),.word(fill_word),.word_index(),
        .done_valid(a_done),.done_ok(a_ok),.done_ready(fill_finish_ready&&owns_axis),
        .request_valid(a_req),.request_ready(request_ready&&owns_axis),
        .request_op(a_op),.request_lhs(a_lhs),.request_rhs(a_rhs),
        .result_valid(result_valid&&owns_axis),.result_ready(a_want),.result_declined,.result_value);
    assign fill_cancel_ack=fill_cancel && a_cancel_ack;
    always_ff @(posedge clk) begin
        if(!active) state<=IDLE;
        else begin
            if(begin_ready && begin_valid) anchor_q<=anchor_hi;
            case(state)
                IDLE: if(fill_request_valid && fill_request_ready) begin
                    axis_q<=fill_axis; tile_q<=fill_tile; size_q<=4'(fill_size)+4'd3;
                    if(request_anchor_bad) state<=FAILED;
                    else if(c_valid) state<=c_ok ? LAUNCH : FAILED;
                    else state<=COEFF;
                end
                COEFF: if(c_ready) state<=WAIT_COEFF;
                WAIT_COEFF: if(c_valid) state<=c_ok ? LAUNCH : FAILED;
                LAUNCH: if(a_ready) state<=GIVE_BASE;
                GIVE_BASE: if(a_word_ready) state<=GIVE_SLOPE;
                GIVE_SLOPE: if(a_word_ready) state<=GIVE_Q;
                GIVE_Q: if(a_word_ready) state<=STREAM;
                STREAM, FAILED: if(fill_finish_valid && fill_finish_ready) state<=IDLE;
                default: state<=IDLE;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(!active) !(a_req && c_req));
    assert property (@(posedge clk) disable iff(!active)
        fill_finish_valid && !fill_finish_ready |=> fill_finish_valid && $stable(fill_finish_ok));
    assert property (@(posedge clk) disable iff(!active) fill_word_valid |-> owns_axis);
`endif
endmodule

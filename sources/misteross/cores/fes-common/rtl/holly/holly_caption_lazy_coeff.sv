// Replay the held geometry scratch only on the first row miss. Both axes
// borrow the same result without retaining a duplicate canonical key RAM.
module holly_caption_lazy_coeff #(parameter bit ENABLE_EXACT_VQ=0) (
    input logic clk, reset, cancel, close_visit,
    input logic begin_valid,
    output logic begin_ready,
    input logic [1:0] anchor_hi,
    input logic exact_vq,
    input logic replay_ready, replay_valid,
    output logic replay_start, replay_active, replay_word_ready,
    input logic [31:0] replay_word,
    input logic compute_valid,
    output logic compute_ready,
    output logic coeff_valid, coeff_ok,
    input logic coeff_read,
    input logic [3:0] coeff_addr,
    output logic [31:0] coeff_data,
    output logic request_valid,
    input logic request_ready,
    output logic [2:0] request_op,
    output logic [31:0] request_lhs, request_rhs,
    input logic result_valid,
    output logic result_ready,
    input logic result_declined,
    input logic [31:0] result_value
);
    typedef enum logic [1:0] {IDLE, SEALED, COMPUTING, COEFF} state_t;
    state_t state;
    wire active=!(reset || cancel || close_visit);
    assign replay_active=active && state==COMPUTING;
    assign replay_start=compute_valid && compute_ready;
    logic engine_ready,source_ready,done,unsupported;
    holly_separable_coeff_sched_hard #(.ENABLE_EXACT_VQ(ENABLE_EXACT_VQ)) coeff (
        .clk,.reset,.cancel(!active),.start(replay_start),.eligible(1'b1),
        .anchor_hi,.exact_vq,.source_valid(replay_active && replay_valid),.source_ready,.source(replay_word),
        .ready(engine_ready),.done,.unsupported,
        .coeff_read(coeff_valid && coeff_ok && coeff_read),.coeff_addr,.coeff_data,
        .request_valid,.request_ready,.request_op,.request_lhs,.request_rhs,
        .result_valid,.result_ready,.result_declined,.result_value);
    assign begin_ready=active && state==IDLE;
    assign replay_word_ready=replay_active && source_ready;
    assign compute_ready=active && state==SEALED && engine_ready && replay_ready;
    assign coeff_valid=active && state==COEFF;
    always_ff @(posedge clk) begin
        if(!active) begin state<=IDLE; coeff_ok<=0; end
        else case(state)
            IDLE: if(begin_valid) begin coeff_ok<=0; state<=SEALED; end
            SEALED: if(replay_start) state<=COMPUTING;
            COMPUTING: if(done) begin coeff_ok<=!unsupported; state<=COEFF; end
            COEFF: ;
            default: state<=IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(!active)
        coeff_valid |=> coeff_valid && $stable(coeff_ok));
    assert property (@(posedge clk) disable iff(!active) request_valid |-> state==COMPUTING);
`endif
endmodule

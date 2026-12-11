// Private exact post-DDA evaluator. The caller owns the signed accumulator,
// tile/context and later unchanged index/texture path. This unit claims one
// scalar arithmetic transaction at a time through the ordinary binary port.
module holly_dyadic_pixel_eval #(
    parameter bit CAPTURE_RECIP = 1'b1
) (
    input logic clk, reset, cancel,
    input logic in_valid,
    output logic in_ready,
    input logic signed [39:0] accumulator,
    input logic [7:0] emin,
    input logic [31:0] reciprocal,
    output logic out_valid,
    input logic out_ready,
    output logic out_declined,
    output logic [31:0] affine, projected,

    output logic request_valid,
    input logic request_ready,
    output logic [2:0] request_op,
    output logic [31:0] request_lhs, request_rhs,
    input logic result_valid,
    output logic result_ready,
    input logic result_declined,
    input logic [31:0] result_value
);
    localparam logic [2:0] ADD=0, SUB=1, MUL=2;
    typedef enum logic [1:0] {IDLE, REQUEST, RESPONSE, OUT} state_t;
    typedef enum logic [1:0] {LOW, HIGH, JOIN, PROJECT} phase_t;
    state_t state;
    phase_t phase;
    // The biased bit-pattern buffers become low/high terms, then
    // affine/projected. No independent normalizer or sign/magnitude-wide
    // register is needed. Their contents are public only with out_valid.
    logic [31:0] a_buf, b_buf;
    wire [31:0] q_buf;
    if(CAPTURE_RECIP) begin : local_reciprocal
        logic [31:0] captured_q;
        always_ff @(posedge clk) begin
            if(in_valid && in_ready && legal && accumulator!=0) captured_q<=reciprocal;
        end
        assign q_buf=captured_q;
    end else begin : caller_owns_reciprocal
        // The row context holds this word for the entire fill, including
        // stalled requests and responses. No per-pixel copy is needed.
        assign q_buf=reciprocal;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff(reset || cancel)
            state!=IDLE |-> $stable(reciprocal));
`endif
    end

    wire [19:0] hi = accumulator[39:20];
    wire [19:0] lo = accumulator[19:0];
    wire [19:0] hi_abs = hi[19] ? -hi : hi;
    wire [7:0] ehi = emin + 8'd20;
    wire legal = emin>=8'd63 && emin<=8'd143 &&
                 accumulator!=40'sh80_0000_0000 &&
                 !reciprocal[31] &&
                 reciprocal[30:23]!=0 && reciprocal[30:23]!=255;
    wire normalized = result_value[30:23]!=0 && result_value[30:23]!=255;
    // These requests have no mathematical zero result. Standalone limb
    // zeros were elided, join was preconditioned on accumulator!=0 and
    // projection sees nonzero normals. Reject silent FTZ zeros even if
    // the provider did not assert decline. Low/high conversion is unsigned.
    wire bad = result_declined || !normalized ||
               ((phase==LOW || phase==HIGH) && result_value[31]);
    wire enabled = !reset && !cancel;
    assign in_ready = enabled && state==IDLE;
    assign out_valid = enabled && state==OUT;
    assign affine = b_buf;
    assign projected = a_buf;
    assign request_valid = enabled && state==REQUEST;
    assign result_ready = enabled && state==RESPONSE;
    always_comb begin
        case (phase)
            LOW: begin
                request_op=SUB;
                request_lhs=a_buf;
                request_rhs={a_buf[31:23],23'd0};
            end
            HIGH: begin
                request_op=SUB;
                request_lhs={1'b0,b_buf[30:0]};
                request_rhs={1'b0,b_buf[30:23],23'd0};
            end
            JOIN: begin
                request_op=ADD;
                request_lhs=b_buf;
                request_rhs=a_buf;
            end
            default: begin
                request_op=MUL;
                request_lhs=b_buf;
                request_rhs=q_buf;
            end
        endcase
    end
    always_ff @(posedge clk) begin
        if(!enabled) begin
            state<=IDLE;
            out_declined<=0;
        end else case(state)
            IDLE: if(in_valid) begin
                out_declined<=!legal;
                if(!legal || accumulator==0) begin
                    a_buf<=0; b_buf<=0;
                    state<=OUT;
                end else begin
                    a_buf<=lo==0 ? 32'd0 : {1'b0,emin,3'b0,lo};
                    b_buf<={hi[19],ehi,3'b0,hi_abs};
                    phase<=lo==0 ? HIGH : LOW;
                    state<=REQUEST;
                end
            end
            REQUEST: if(request_ready) state<=RESPONSE;
            RESPONSE: if(result_valid) begin
                if(bad) begin
                    a_buf<=0; b_buf<=0;
                    out_declined<=1;
                    state<=OUT;
                end else begin
                    state<=REQUEST;
                    case(phase)
                        LOW: if(b_buf[22:0]==0) begin
                            // Signed high limb is zero. Keep the low affine
                            // value, already represented exactly.
                            b_buf<=result_value;
                            phase<=PROJECT;
                        end else begin
                            a_buf<=result_value;
                            phase<=HIGH;
                        end
                        HIGH: begin
                            b_buf<={b_buf[31],result_value[30:0]};
                            phase<=a_buf[30:0]==0 ? PROJECT : JOIN;
                        end
                        JOIN: begin
                            b_buf<=result_value;
                            phase<=PROJECT;
                        end
                        default: begin
                            a_buf<=result_value;
                            state<=OUT;
                        end
                    endcase
                end
            end
            OUT: if(out_ready) state<=IDLE;
            default: state<=IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || cancel)
        request_valid && !request_ready |=> request_valid && $stable({request_op,request_lhs,request_rhs}));
    assert property (@(posedge clk) disable iff (reset || cancel)
        out_valid && !out_ready |=> out_valid && $stable({affine,projected,out_declined}));
    assert property (@(posedge clk) disable iff (reset || cancel)
        request_valid |-> !result_ready && !in_ready && !out_valid);
`endif
endmodule

// Exact normal binary32 reciprocal for a serialized Holly point context.
// Zero, denormal, NaN, infinity, and a non-normal result decline. No
// hardware division operator, table approximation, or gradual underflow.
module holly_point_recip_normal #(parameter bit THREE_BITS = 0) (
    input  logic clk, reset, cancel,
    input  logic in_valid,
    output logic in_ready,
    input  logic [31:0] operand,
    output logic out_valid,
    input  logic out_ready,
    output logic declined,
    output logic [31:0] value
);
    logic busy, round_pending, negative;
    logic [7:0] exponent_out;
    logic [4:0] left;
    logic [23:0] denominator, remainder, quotient;
    wire [7:0] exp_in = operand[30:23];
    wire power_two = operand[22:0] == 0;
    wire supported = exp_in != 0 && exp_in <= (power_two ? 8'd253 : 8'd252);
    wire [24:0] diff = {remainder,1'b0} - {1'b0,denominator};
    // The true difference is in (-2^24,2^24), by remainder < denominator.
    wire digit = !diff[24];
    wire [23:0] single_r = digit ? diff[23:0] : {remainder[22:0],1'b0};
    wire [23:0] next_r, next_q;
    if (THREE_BITS) begin : radix_eight
        // Each subtraction consumes one bit and leaves r < d.
        // Reuse the leading trial and cascade two more instead of
        // evaluating seven multiples and selecting a full remainder.
        wire [24:0] diff2 = {single_r,1'b0} - {1'b0,denominator};
        wire [23:0] rest2 = diff2[24] ? {single_r[22:0],1'b0} : diff2[23:0];
        wire [24:0] diff3 = {rest2,1'b0} - {1'b0,denominator};
        assign next_r = diff3[24] ? {rest2[22:0],1'b0} : diff3[23:0];
        wire [2:0] digits = {digit,!diff2[24],!diff3[24]};
        assign next_q = {quotient[20:0],digits};
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset || cancel)
            busy |-> next_r < denominator &&
                {remainder,3'b0} == 27'(digits)*27'(denominator)+27'(next_r));
`endif
    end else begin : radix_two
        assign next_r = single_r;
        assign next_q = {quotient[22:0],digit};
    end
    // A halfway case requires denominator to have 2^48 as a factor,
    // from 2^48 = denominator*(2*integer_quotient+1). The 24-bit
    // normalized denominator is smaller. Therefore strict > implements
    // nearest-even without a special tie datapath for this numerator.
    // One additional terminal edge lets the same subtraction compare the
    // final remainder against half the denominator. The quotient register
    // holds the rounded mantissa until the downstream response is taken.
    wire up = !diff[24] && |diff[23:0];
    assign in_ready = !reset && !cancel && !busy && !round_pending && !out_valid;
    assign value = {negative,exponent_out,quotient[22:0]};

    always_ff @(posedge clk) begin
        if (reset || cancel) begin
            busy <= 0;
            round_pending <= 0;
            out_valid <= 0;
            declined <= 0;
        end else if (out_valid) begin
            if (out_ready) out_valid <= 0;
        end else if (round_pending) begin
            round_pending <= 0;
            out_valid <= 1;
            if(up) quotient[22:0] <= quotient[22:0]+1'b1;
        end else if (busy) begin
            remainder <= next_r;
            quotient <= next_q;
            left <= left - 1'b1;
            if (left==1) begin
                busy <= 0;
                round_pending <= 1;
            end
        end else if (in_valid) begin
            declined <= !supported;
            if (!supported) begin
                out_valid <= 1;
                negative <= 0;
                exponent_out <= 0;
                quotient <= 0;
            end else if (power_two) begin
                out_valid <= 1;
                negative <= operand[31];
                exponent_out <= 8'd254-exp_in;
                quotient <= 0;
            end else begin
                negative <= operand[31];
                exponent_out <= 8'd253-exp_in;
                denominator <= {1'b1,operand[22:0]};
                remainder <= 24'h80_0000; // 2^23 then 24 zero digits -> 2^47
                quotient <= 0;
                left <= THREE_BITS ? 8 : 24;
                busy <= 1;
            end
        end
    end

`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || cancel)
        busy |-> denominator > remainder && denominator > 24'h800000 && left > 0 && left <= 24);
    assert property (@(posedge clk) disable iff (reset || cancel)
        busy && left == 1 |-> next_q[23] && next_q != 24'hffffff &&
            {next_r,1'b0} != {1'b0,denominator});
`endif
endmodule

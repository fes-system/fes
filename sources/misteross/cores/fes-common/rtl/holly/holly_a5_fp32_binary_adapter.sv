// Private interface experiment. No soft floating point lives in this RTL.
// Native add/mult IP wrappers consume one operand pair per edge and are
// always enabled. Their result inputs must have the stated edge latency.
module holly_a5_fp32_binary_adapter #(
    parameter integer ADD_LATENCY=2,
    parameter integer MUL_LATENCY=2
) (
    input logic clk, reset, cancel, start,
    input logic [2:0] op,
    input logic [31:0] lhs, rhs,
    output logic ready, done, unsupported,
    output logic [31:0] result,
    output wire [31:0] add_a, add_b, mul_a, mul_b,
    input logic [31:0] add_result, mul_result
);
    localparam logic [2:0] ADD=0, SUB=1, MUL=2;
    localparam integer L= ADD_LATENCY>MUL_LATENCY ? ADD_LATENCY : MUL_LATENCY;
    localparam integer CW=$clog2(L+1);
    logic [CW-1:0] pending;
    logic result_mul;
    wire [31:0] signed_rhs = {rhs[31]^(op==SUB),rhs[30:0]};
    wire [7:0] el=lhs[30:23], er=rhs[30:23];
    wire zl=lhs[30:0]==0, zr=rhs[30:0]==0;
    wire valid_l=el!=255 && (el!=0 || zl);
    wire valid_r=er!=255 && (er!=0 || zr);
    wire [8:0] expsum={1'b0,el}+{1'b0,er};
    wire cancels=lhs[30:0]==signed_rhs[30:0] && (lhs[31]^signed_rhs[31]);
    wire [31:0] add_bypass = zl && zr ? {lhs[31]&signed_rhs[31],31'b0} :
                zl ? signed_rhs : zr ? lhs : 32'd0;
    wire [31:0] hard_word=result_mul ? mul_result : add_result;
    wire hard_word_normal=hard_word[30:23]!=0 && hard_word[30:23]!=255;
    assign ready=pending==0 && !reset && !cancel;
    assign add_a=signed_rhs;
    assign add_b=lhs;
    assign mul_a=lhs;
    assign mul_b=rhs;
    always_ff @(posedge clk) begin
        if(reset || cancel) begin
            pending<=0;
            done<=0;
            unsupported<=0;
        end else begin
            done<=0;
            unsupported<=0;
            if(pending!=0) begin
                pending<=pending-1'b1;
                if(pending==1) begin
                    done<=1;
                    // In this path all exact zeros were bypassed. A zero
                    // from the atom could be silent FTZ. Never accept it.
                    unsupported<=!hard_word_normal;
                    result<=hard_word_normal ? hard_word : 32'd0;
                end
            end else if(start) begin
                if(!valid_l || !valid_r || op>MUL ||
                    (op==MUL && !zl && !zr && expsum<9'd128)) begin
                    done<=1;
                    unsupported<=1;
                    result<=0;
                end else if(op==MUL && (zl || zr)) begin
                    done<=1;
                    result<={lhs[31]^rhs[31],31'd0};
                end else if((op==ADD || op==SUB) && (zl || zr || cancels)) begin
                    done<=1;
                    result<=add_bypass;
                end else begin
                    result_mul<=op==MUL;
                    pending<=op==MUL ? CW'(MUL_LATENCY) : CW'(ADD_LATENCY);
                end
            end
        end
    end
endmodule

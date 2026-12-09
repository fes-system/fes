module narrow_vote_pipe (
    input logic clk, reset, in_valid, out_ready, half_texture,
    input logic mate_enable,
    input logic [1:0] mate_parity,
    output logic in_ready, out_valid,
    input logic [31:0] q,
    input logic signed [17:0] u,v,
    input logic [71:0] coeff,
    input logic signed [3:0] exponent,
    input logic [3:0] affine,
    output logic [3:0] result
);
    wire advance = !out_valid || out_ready;
    logic phase, pending, possible;
    assign in_ready = !reset && advance && !phase;
    wire signed [14:0] u10=15'((19'(u)+19'sd8)>>>4);
    wire signed [14:0] v10=15'((19'(v)+19'sd8)>>>4);
    logic signed [28:0] n[4];
    logic [36:0] scaled_q;
    for(genvar d=0;d<2;d++) begin : derivative
        (* multstyle = "dsp" *) wire signed [26:0] gu=u10*$signed(coeff[(3-d*3)*12+:12]);
        (* multstyle = "dsp" *) wire signed [26:0] gv=v10*$signed(coeff[(3-d*3)*12+:12]);
        assign n[d*2]=(29'($signed(coeff[(5-d*3)*12+:12]))<<<10)-29'(gu);
        assign n[d*2+1]=(29'($signed(coeff[(4-d*3)*12+:12]))<<<10)-29'(gv);
    end
    always_comb begin
        if(exponent<=0) scaled_q=37'(q)<<4'(-exponent);
        else scaled_q=(37'(q)+(37'd1<<(4'(exponent)-1)))>>4'(exponent);
        scaled_q=scaled_q<<half_texture;
    end
    wire [3:0][28:0] abs_residual={
        $unsigned(n[3]<0?-n[3]:n[3]),$unsigned(n[2]<0?-n[2]:n[2]),
        $unsigned(n[1]<0?-n[1]:n[1]),$unsigned(n[0]<0?-n[0]:n[0])};
    logic [3:0][20:0] mags;
    logic [1:0][28:0] q_token;
    logic [1:0][39:0] mate_q;
    for (genvar d=0; d<2; ++d) begin : mate
        // At-point gradient numerator is unchanged. For the finite
        // derivative to the adjacent lane the denominator is Q±dQ.
        wire signed [39:0] grad = 40'($signed(coeff[(3-d*3)*12+:12])) <<< (half_texture ? 11 : 10);
        wire signed [39:0] at_q = $signed({3'b000,scaled_q}) <<< 10;
        assign mate_q[d] = at_q + (mate_enable ? (mate_parity[d] ? -grad : grad) : 40'sd0);
    end
    wire mate_ok = !mate_enable || ((mate_q[0][39:29]=='0) && (mate_q[1][39:29]=='0) &&
                                    mate_q[0]!=0 && mate_q[1]!=0);
    logic [3:0] base;
    wire [3:0] threshold = phase ? base : base-1'b1;
    logic [1:0][1:0] axes;
    logic valid_1, valid_2, upper_1, upper_2;
    logic [3:0] base_1, base_2;
    logic [1:0][1:0] upper_result;
    always_ff @(posedge clk) begin
        if(reset) begin
            phase<=0;pending<=0;valid_1<=0;valid_2<=0;out_valid<=0;
        end else if(advance) begin
            // Only a captured operand schedules the upper phase. A low
            // phase with no operand still emits the prior pending lower.
            phase<=!phase && in_valid;
            if(!phase) begin
                pending<=in_valid;
                if(in_valid) begin
                    base<=affine;
                    possible<=q!=0 && !(|scaled_q[36:19]) && mate_ok && affine<=7 &&
                              !(|{abs_residual[0][28:21],abs_residual[1][28:21],
                                  abs_residual[2][28:21],abs_residual[3][28:21]});
                    q_token<={mate_q[1][28:0],mate_q[0][28:0]};
                    for(int i=0;i<4;i++) mags[i]<=abs_residual[i][20:0];
                end
            end
            valid_1<=pending;valid_2<=valid_1;
            upper_1<=phase;upper_2<=upper_1;
            base_1<=base;base_2<=base_1;
            out_valid<=valid_2 && !upper_2;
            if(valid_2) begin
                if(upper_2) upper_result<=axes;
                else if(upper_result[0]==1 || upper_result[1]==1) result<=base_2+1'b1;
                else if(base_2!=0 && upper_result=='0 && axes=='0) result<=base_2-1'b1;
                else result<=base_2;
            end
        end
    end
    for (genvar a=0;a<2;a++) begin : axis
        wire [28:0] ax=29'(mags[a*2])<<(4'd8-threshold);
        wire [28:0] bx=29'(mags[a*2+1])<<(4'd8-threshold);
        wire [28:0] hi=ax>=bx?ax:bx;
        wire [28:0] lo=ax>=bx?bx:ax;
        wire [28:0] maxv=hi>=q_token[a]?hi:q_token[a];
        logic [4:0] shift;
        logic [1:0] cheap;
        always_comb begin
            shift=0;
            for(int i=14;i<29;i++) if(maxv[i]) shift=5'(i-13);
            cheap=2;
            if(possible && q_token[a]!=0 && threshold<=8) begin
                if((37'(hi)<<7)>=37'(q_token[a])*37'd182) cheap=1;
                else if(((37'(hi)<<1)+37'(lo))<<6 < 37'(q_token[a])*37'd181) cheap=0;
            end
        end
        logic valid_vote_1,valid_vote_2;
        logic [1:0] cheap_1,cheap_2;
        logic inexact_1,inexact_2;
        logic [13:0] norm_a,norm_b,norm_q;
        logic [30:0] uncertain_hr_2,uncertain_q_2;
        (* multstyle = "dsp" *) logic [27:0] aa,bb,qq;
        always_ff @(posedge clk) if(advance) begin
            norm_a<=14'(ax>>shift); norm_b<=14'(bx>>shift); norm_q<=14'(q_token[a]>>shift);
            cheap_1<=cheap;cheap_2<=cheap_1;
            valid_vote_1<=possible && q_token[a]!=0 && threshold<=8;valid_vote_2<=valid_vote_1;
            inexact_1<=shift!=0;inexact_2<=inexact_1;
            aa<=norm_a*norm_a;bb<=norm_b*norm_b;qq<=norm_q*norm_q;
            uncertain_hr_2<=((31'(norm_a)+31'(norm_b))<<1)+31'd2;
            uncertain_q_2<=(31'(norm_q)<<2)+31'd2;
        end
        wire [30:0] norm2=31'(aa)+31'(bb);
        wire [30:0] high_norm=norm2+(inexact_2?uncertain_hr_2:31'd0);
        wire [30:0] twice_q=31'(qq)<<1;
        always_comb begin
            axes[a]=cheap_2;
            if(valid_vote_2 && cheap_2==2) begin
                if(norm2>=twice_q+(inexact_2?uncertain_q_2:31'd0)) axes[a]=1;
                else if(high_norm<twice_q) axes[a]=0;
            end
        end
    end
endmodule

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
    logic busy, possible;
    logic [1:0] step;
    assign in_ready = !reset && advance && (!busy || step==2'd3);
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

    logic [3:0] base, base_1, base_2;
    logic [1:0] tag_1, tag_2;
    logic valid_1, valid_2;
    logic upper_any, upper_zero, lower_zero;
    wire [3:0] threshold = step[1] ? base-1'b1 : base;
    wire [20:0] mag_a = step[0] ? mags[2] : mags[0];
    wire [20:0] mag_b = step[0] ? mags[3] : mags[1];
    wire [28:0] q_axis = q_token[step[0]];
    wire [28:0] ax=29'(mag_a)<<(4'd8-threshold);
    wire [28:0] bx=29'(mag_b)<<(4'd8-threshold);
    wire [28:0] hi=ax>=bx?ax:bx;
    wire [28:0] lo=ax>=bx?bx:ax;
    wire [28:0] maxv=hi>=q_axis?hi:q_axis;
    logic [4:0] shift;
    logic [1:0] cheap, cheap_1, cheap_2, vote;
    always_comb begin
        shift=0;
        for(int i=14;i<29;i++) if(maxv[i]) shift=5'(i-13);
        cheap=2;
        if(possible && q_axis!=0 && threshold<=8) begin
            if((37'(hi)<<7)>=37'(q_axis)*37'd182) cheap=1;
            else if(((37'(hi)<<1)+37'(lo))<<6 < 37'(q_axis)*37'd181) cheap=0;
        end
    end
    logic valid_vote_1,valid_vote_2;
    logic inexact_1,inexact_2;
    logic [13:0] norm_a,norm_b,norm_q;
    logic [30:0] uncertain_hr_2,uncertain_q_2;
    (* multstyle = "dsp" *) logic [27:0] aa,bb,qq;
    wire [30:0] norm2=31'(aa)+31'(bb);
    wire [30:0] high_norm=norm2+(inexact_2?uncertain_hr_2:31'd0);
    wire [30:0] twice_q=31'(qq)<<1;
    always_comb begin
        vote=cheap_2;
        if(valid_vote_2 && cheap_2==2) begin
            if(norm2>=twice_q+(inexact_2?uncertain_q_2:31'd0)) vote=1;
            else if(high_norm<twice_q) vote=0;
        end
    end
    always_ff @(posedge clk) begin
        if(reset) begin
            busy<=0; step<=0; valid_1<=0; valid_2<=0; out_valid<=0;
        end else if(advance) begin
            if(in_valid && in_ready) begin
                busy<=1;
                step<=0;
                base<=affine;
                possible<=q!=0 && !(|scaled_q[36:19]) && mate_ok && affine<=7 &&
                              !(|{abs_residual[0][28:21],abs_residual[1][28:21],
                                  abs_residual[2][28:21],abs_residual[3][28:21]});
                q_token<={mate_q[1][28:0],mate_q[0][28:0]};
                for(int i=0;i<4;i++) mags[i]<=abs_residual[i][20:0];
            end else if(busy) begin
                step<=step+1'b1;
                if(step==3) busy<=0;
            end
            valid_1<=busy; valid_2<=valid_1;
            tag_1<=step; tag_2<=tag_1;
            base_1<=base; base_2<=base_1;
            out_valid<=valid_2 && tag_2==3;
            if(valid_2) case(tag_2)
                0: begin upper_any<=vote==1; upper_zero<=vote==0; end
                1: begin upper_any<=upper_any || vote==1; upper_zero<=upper_zero && vote==0; end
                2: lower_zero<=vote==0;
                3: begin
                    if(upper_any) result<=base_2+1'b1;
                    else if(base_2!=0 && upper_zero && lower_zero && vote==0) result<=base_2-1'b1;
                    else result<=base_2;
                end
            endcase
        end
        if(advance) begin
            norm_a<=14'(ax>>shift); norm_b<=14'(bx>>shift); norm_q<=14'(q_axis>>shift);
            cheap_1<=cheap;cheap_2<=cheap_1;
            valid_vote_1<=possible && q_axis!=0 && threshold<=8;valid_vote_2<=valid_vote_1;
            inexact_1<=shift!=0;inexact_2<=inexact_1;
            aa<=norm_a*norm_a;bb<=norm_b*norm_b;qq<=norm_q*norm_q;
            uncertain_hr_2<=((31'(norm_a)+31'(norm_b))<<1)+31'd2;
            uncertain_q_2<=(31'(norm_q)<<2)+31'd2;
        end
    end
endmodule

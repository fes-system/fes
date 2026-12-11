module narrow_vote_pipe #(parameter bit PREPARED_Q=0) (
    input logic clk, reset, in_valid, out_ready, half_texture,
    input logic mate_enable,
    input logic [1:0] mate_parity,
    output logic in_ready, out_valid,
    input logic [31:0] q,
    input logic signed [2:0] uv_adjust,
    input logic signed [17:0] u,v,
    input logic [71:0] coeff,
    input logic signed [3:0] exponent,
    input logic [3:0] affine,
    input logic wide_enable,
    input logic [3:0] wide_cap,
    output logic [3:0] result,
    output logic wide_exact, wide_retry
);
    wire advance = !out_valid || out_ready;
    logic busy, possible;
    logic [1:0] step;
    assign in_ready = !reset && advance && (!busy || step==2'd3);
    wire signed [14:0] u10=15'((19'(u)+19'sd8)>>>4);
    wire signed [14:0] v10=15'((19'(v)+19'sd8)>>>4);
    logic [36:0] scaled_q;
    always_comb begin
        if(PREPARED_Q || wide_enable) scaled_q=37'(q[18:0]);
        else if(exponent<=0) scaled_q=37'(q)<<4'(-exponent);
        else scaled_q=(37'(q)+(37'd1<<(4'(exponent)-1)))>>4'(exponent);
        scaled_q=scaled_q<<half_texture;
    end
    wire front_x=!busy || step==2'd3;
    logic signed [14:0] hold_u,hold_v;
    logic [35:0] hold_coeff;
    logic [18:0] hold_scaled;
    logic hold_half,hold_en,hold_side;
    logic [1:0] hold_uv_adjust;
    wire signed [14:0] front_u=front_x?u10:hold_u,front_v=front_x?v10:hold_v;
    wire [35:0] front_coeff=front_x?coeff[71:36]:hold_coeff;
    wire [18:0] front_scaled=front_x?scaled_q[18:0]:hold_scaled;
    wire front_half=front_x?half_texture:hold_half;
    wire front_en=front_x?mate_enable:hold_en;
    wire front_side=front_x?mate_parity[0]:hold_side;
    wire signed [11:0] cq=front_coeff[11:0];
    (* multstyle = "dsp" *) wire signed [26:0] gu=front_u*cq,gv=front_v*cq;
    wire direct_five = wide_enable && wide_cap==5;
    wire width_six = wide_enable && wide_cap==6;
    wire wide_cap_valid = wide_enable &&
                         (wide_cap==5 || wide_cap==6 || wide_cap==7 || wide_cap==8);
    // A negative exponent is the net D=1 adjustment on a centered
    // 128-wide VQ texture. Move it into the comparison threshold so
    // neither numerator loses low bits before the squared comparison.
    wire finer = uv_adjust[2];
    wire [1:0] issue_uv_adjust = (direct_five || width_six || finer) ? 2'd0 : uv_adjust[1:0];
    wire [1:0] active_uv_adjust=front_x ? issue_uv_adjust : hold_uv_adjust;
    wire signed [28:0] before_n0=(29'($signed(front_coeff[35:24]))<<<10)-29'(gu);
    wire signed [28:0] before_n1=(29'($signed(front_coeff[23:12]))<<<10)-29'(gv);
    wire signed [31:0] uv_n0=32'(before_n0)<<<active_uv_adjust;
    wire signed [31:0] uv_n1=32'(before_n1)<<<active_uv_adjust;
    wire signed [28:0] n0=uv_n0[28:0],n1=uv_n1[28:0];
    wire safe_uv_n=uv_n0==32'(n0) && uv_n1==32'(n1);
    // Both vote orders store 22-bit unsigned magnitudes. Normalize
    // both out of the full representable magnitude range and still
    // reject the asymmetric two's-complement endpoint -2^22.
    function automatic logic fits(input logic [28:0] n);
        return (n[28:22]=={7{n[28]}}) && (!n[28] || (|n[21:0]));
    endfunction
    function automatic logic [21:0] mag(input logic [28:0] n);
        return 22'(n[28] ? -n : n);
    endfunction
    // Qualifying the original 37-bit scaled Q before taking [18:0]
    // bounds each valid signed sum to 31 bits. Only [28:0] can be valid.
    wire signed [30:0] at_q=$signed({2'b0,front_scaled,10'b0});
    wire signed [30:0] grad=31'(cq)<<< (front_half ? 11 : 10);
    wire signed [30:0] axis_q=at_q+(front_en ? (front_side?-grad:grad) : 31'sd0);
    wire expanded_fits=safe_uv_n&&fits(n0)&&fits(n1);
    wire mate_q_valid=!(|axis_q[30:29]) && axis_q!=0;
    wire axis_ok=(expanded_fits || rescue_axis)&&(!front_en || mate_q_valid);
    logic both_possible;
    logic token_possible_1,token_possible_2;
    logic [3:0][21:0] mags;
    logic [1:0][28:0] resident_q;
    logic [3:0] base, base_1, base_2;
    logic [1:0] tag_1, tag_2;
    logic valid_1, valid_2;
    logic upper_any, upper_zero, lower_zero;
    logic wide_mode, wide_cap_eight, wide_cap_five, wide_cap_six, wide_1, wide_2;
    logic [1:0] wide_origin_bias;
    wire [3:0] cap = wide_cap_five ? 4'd5 : wide_cap_six ? 4'd6 : wide_cap_eight ? 4'd8 : 4'd7;
    // The overflow repair is for VQ 7/8 only. Y takes the same captured
    // mode as its coefficients, independently of the current issue pins.
    wire front_wide_vq=front_x ? (wide_enable&&(wide_cap==7 || wide_cap==8)) :
                                 (wide_mode&&!wide_cap_five&&!wide_cap_six);
    // Keep an otherwise overflowing p=1 gradient in the existing 22-bit
    // magnitude domain by representing both parts of its ratio at half
    // scale. Divide Q after forming the signed mate sum, and only exactly.
    // The stock Q bounds apply before any rescue. The valid old path and
    // the Direct threshold-relative representation are unchanged.
    wire rescue_axis=front_wide_vq && active_uv_adjust==1 && front_en &&
                     !expanded_fits && fits(before_n0) && fits(before_n1) &&
                     mate_q_valid && !axis_q[0] && (|axis_q[28:1]);
    wire [28:0] store_q=rescue_axis ? {1'b0,axis_q[28:1]} : axis_q[28:0];
    wire [21:0] store_mag0=mag(rescue_axis ? before_n0 : n0);
    wire [21:0] store_mag1=mag(rescue_axis ? before_n1 : n1);
    // Legacy slots are X upper, Y upper, X lower, Y lower. The wide
    // mode uses X low, X high, Y low, Y high, still on four slots.
    wire axis = wide_mode ? step[1] : step[0];
    wire [21:0] mag_a = axis ? mags[2] : mags[0];
    wire [21:0] mag_b = axis ? mags[3] : mags[1];
    wire [28:0] q_axis = resident_q[axis];
    wire [21:0] either_mag = mag_a | mag_b;
    logic [4:0] mag_msb, q_msb;
    always_comb begin
        mag_msb=0; q_msb=0;
        for(int i=1;i<22;i++) if(either_mag[i]) mag_msb=5'(i);
        for(int i=1;i<29;i++) if(q_axis[i]) q_msb=5'(i);
    end
    wire signed [5:0] seed=$signed({1'b0,mag_msb})-$signed({1'b0,q_msb})+6'sd7-$signed({4'd0,wide_origin_bias});
    wire signed [5:0] probe_t=seed+$signed({5'b00000,step[0]});
    wire active_wide_probe=(|either_mag) && (probe_t>=0) && (probe_t<$signed({2'b00,cap}));
    wire [3:0] legacy_threshold=step[1] ? base-1'b1 : base;
    wire [3:0] threshold=wide_mode ? (active_wide_probe ? probe_t[3:0]+4'(wide_origin_bias) : 4'd0) : legacy_threshold;
    wire threshold_valid=wide_mode ? active_wide_probe : threshold<=8;
    function automatic logic [3:0] clip_level(input logic signed [5:0] level,
                                               input logic [3:0] width_cap);
        if(level<=0) return 4'd0;
        if(level>=$signed({2'b00,width_cap})) return width_cap;
        return level[3:0];
    endfunction
    logic [3:0] seed_low_1, seed_low_2, seed_high_1, seed_high_2;
    logic [3:0] bound_lo_1, bound_lo_2, bound_hi_1, bound_hi_2;
    logic [3:0] prev_low, prev_high, x_low, x_high;
    logic [3:0] axis_low, axis_high;
    wire [3:0] pair_low=axis_low>x_low ? axis_low : x_low;
    wire [3:0] pair_high=axis_high>x_high ? axis_high : x_high;
    wire [29:0] ax=30'(mag_a)<<(4'd8-threshold);
    wire [29:0] bx=30'(mag_b)<<(4'd8-threshold);
    wire [29:0] hi=ax>=bx?ax:bx;
    wire [29:0] lo=ax>=bx?bx:ax;
    wire [4:0] scaled_mag_msb=mag_msb + (5'd8-{1'b0,threshold});
    wire [4:0] legacy_top=((|either_mag) && scaled_mag_msb>q_msb) ? scaled_mag_msb : q_msb;
    wire [4:0] wide_top=q_msb+5'(!step[0]);
    wire [4:0] top=wide_mode ? wide_top : legacy_top;
    // Legacy out-of-range slots have no vote. Both modes use the same
    // normalization as the normalized max for every actual vote.
    wire [4:0] shift=(threshold_valid && top>5'd13) ? top-5'd13 : 5'd0;
    logic [1:0] cheap, cheap_1, cheap_2, vote;
    wire current_possible=step==0 ? possible : both_possible;
    wire output_possible=current_possible && (!wide_mode ||
        (resident_q[0]!=0 && (step==0 || resident_q[1]!=0)));
    wire slot_possible=current_possible && q_axis!=0 && threshold_valid;

    wire [35:0] times3=36'(q_axis)+(36'(q_axis)<<1);
    wire [35:0] times27=times3+(times3<<3);
    wire [35:0] times91=(36'(q_axis)<<6)+times27;

    wire signed [36:0] quick_delta=$signed(37'(hi)<<6)-$signed({1'b0,times91});
    wire signed [38:0] low_delta=(39'(quick_delta)<<<1)+$signed(39'(lo)<<6)+$signed(39'(q_axis));
    wire quick_raise= !quick_delta[36];
    wire quick_drop=low_delta<0;
    always_comb begin
        cheap=2;
        if(slot_possible) begin
            if(quick_raise) cheap=1;
            else if(quick_drop) cheap=0;
        end
    end
    logic valid_vote_1,valid_vote_2;
    logic inexact_1,inexact_2;
    logic [13:0] norm_a,norm_b,norm_q;
    logic [30:0] uncertain_hr_2,uncertain_q_2;
    (* multstyle = "dsp" *) logic [27:0] aa,bb,qq;
    wire [30:0] norm2=31'(aa)+31'(bb);
    wire [30:0] twice_q=31'(qq)<<1;
    // Q and U/V square sums fit 29 unsigned bits. The common signed
    // residual fits 30; the two outward rounding corrections fit 16.
    wire signed [29:0] residual=$signed({1'b0,norm2[28:0]})-$signed({1'b0,twice_q[28:0]});
    wire [15:0] err_q=inexact_2?uncertain_q_2[15:0]:16'd0;
    wire [15:0] err_hr=inexact_2?uncertain_hr_2[15:0]:16'd0;
    wire [16:0] low_plus_err={1'b0,residual[15:0]}+{1'b0,err_hr};
    wire raising=!residual[29] && ((|residual[28:16]) || residual[15:0]>=err_q);
    wire falling=residual[29] && (!( &residual[28:16]) || low_plus_err<17'h10000);
    always_comb begin
        vote=cheap_2;
        if(valid_vote_2 && cheap_2==2) begin
            if(raising) vote=1;
            else if(falling) vote=0;
        end
    end
    always_comb begin
        axis_low=tag_2[0] ? prev_low : seed_low_2;
        axis_high=tag_2[0] ? prev_high : seed_high_2;
        if(vote==1 && bound_hi_2>axis_low) axis_low=bound_hi_2;
        if(vote==0 && bound_lo_2<axis_high) axis_high=bound_lo_2;
    end
    always_ff @(posedge clk) begin
        if(reset) begin
            busy<=0; step<=0; valid_1<=0; valid_2<=0; out_valid<=0;
            wide_exact<=0; wide_retry<=0;
        end else if(advance) begin
            if(in_valid && in_ready) begin
                busy<=1;
                step<=0;
                base<=affine;
                wide_mode<=wide_cap_valid;
                wide_cap_eight<=wide_cap==8;
                wide_cap_five<=wide_cap==5;
                wide_cap_six<=wide_cap==6;
                // Relative to 256 texels, 32 and 64 texels subtract three
                // and two binary orders. A common shift of the coordinates
                // restores that many orders at the threshold instead of
                // widening the stored numerators.
                wide_origin_bias<=direct_five ? ~uv_adjust[1:0] :
                                  width_six ? 2'd2-uv_adjust[1:0] :
                                  finer ? 2'd0-uv_adjust[1:0] : 2'd0;
                possible<=((PREPARED_Q || wide_enable) ? q[19] : q!=0) && !(|scaled_q[36:19]) &&
                          (wide_cap_valid ? affine<=wide_cap : affine<=7) &&
                          (!finer || (wide_enable && wide_cap==7 && half_texture && mate_enable && uv_adjust[1])) &&
                          (!width_six || (uv_adjust[1:0]<=2 && !half_texture && mate_enable)) && axis_ok;
                hold_u<=u10;hold_v<=v10;hold_coeff<=coeff[35:0];
                hold_scaled<=scaled_q[18:0];hold_half<=half_texture;
                hold_en<=mate_enable;hold_side<=mate_parity[1];
                hold_uv_adjust<=issue_uv_adjust;
                resident_q[0]<=store_q;
                mags[0]<=store_mag0;mags[1]<=store_mag1;
            end else if(busy) begin
                if(step==0) begin
                    resident_q[1]<=store_q;
                    mags[2]<=store_mag0;mags[3]<=store_mag1;
                    both_possible<=possible&&axis_ok;
                end
                step<=step+1'b1;
                if(step==3) busy<=0;
            end
            valid_1<=busy; valid_2<=valid_1;
            token_possible_1<=output_possible;token_possible_2<=token_possible_1;
            wide_1<=wide_mode; wide_2<=wide_1;
            seed_low_1<=(|either_mag) ? clip_level(seed,cap) : 4'd0;
            seed_high_1<=(|either_mag) ? clip_level(seed+6'sd2,cap) : 4'd0;
            seed_low_2<=seed_low_1; seed_high_2<=seed_high_1;
            bound_lo_1<=clip_level(probe_t,cap);
            bound_hi_1<=clip_level(probe_t+6'sd1,cap);
            bound_lo_2<=bound_lo_1; bound_hi_2<=bound_hi_1;
            tag_1<=step; tag_2<=tag_1;
            base_1<=base; base_2<=base_1;
            out_valid<=valid_2 && tag_2==3;
            if(valid_2 && wide_2) case(tag_2)
                0,2: begin prev_low<=axis_low; prev_high<=axis_high; end
                1: begin x_low<=axis_low; x_high<=axis_high; end
                3: begin
                    wide_exact<=token_possible_2 && pair_low==pair_high;
                    wide_retry<=token_possible_2 && pair_low!=pair_high &&
                                (base_2<pair_low || base_2>pair_high);
                    result<=token_possible_2 && pair_low==pair_high ? pair_low : base_2;
                end
            endcase
            else if(valid_2) case(tag_2)
                0: begin upper_any<=vote==1; upper_zero<=vote==0; end
                1: begin upper_any<=upper_any || vote==1; upper_zero<=upper_zero && vote==0; end
                2: lower_zero<=vote==0;
                3: begin
                    wide_exact<=0; wide_retry<=0;
                    if(!token_possible_2) result<=base_2;
                    else if(upper_any) result<=base_2+1'b1;
                    else if(base_2!=0 && upper_zero && lower_zero && vote==0) result<=base_2-1'b1;
                    else result<=base_2;
                end
            endcase
        end
        if(advance) begin
            norm_a<=14'(ax>>shift); norm_b<=14'(bx>>shift); norm_q<=14'(q_axis>>shift);
            cheap_1<=cheap;cheap_2<=cheap_1;
            valid_vote_1<=slot_possible;valid_vote_2<=valid_vote_1;
            inexact_1<=shift!=0;inexact_2<=inexact_1;
            aa<=norm_a*norm_a;bb<=norm_b*norm_b;qq<=norm_q*norm_q;
            uncertain_hr_2<=((31'(norm_a)+31'(norm_b))<<1)+31'd2;
            uncertain_q_2<=(31'(norm_q)<<2)+31'd2;
        end
    end
`ifdef VERILATOR
    // Existing sampler passive join expects both input-edge Qs. Keep that
    // oracle simulation-only, and check the actual staggered storage.
    wire [1:0][39:0] mate_q;
    for(genvar d=0;d<2;d=d+1) begin : reference_den
        wire signed [39:0] g=40'($signed(coeff[(3-d*3)*12+:12])) <<<
                                                (half_texture ? 11 : 10);
        wire signed [39:0] at=$signed({3'b000,scaled_q})<<<10;
        assign mate_q[d]=at+(mate_enable ? (mate_parity[d] ? -g : g) : 40'sd0);
    end
    logic [1:0][28:0] q_token;
    logic [1:0] q_rescued;
    // The bounds and squared products above fit without truncation.
    always_ff @(posedge clk) if (!reset && valid_2 && valid_vote_2) begin
        assert(uncertain_hr_2[30:16]==0 && uncertain_q_2[30:16]==0);
        assert(norm2[30:29]==0 && twice_q[30:29]==0);
    end
    // Independent original normalization check while a vote is live.
    always_ff @(posedge clk) if(!reset && advance && busy && slot_possible) begin
        logic [29:0] old_max;
        logic [4:0] old_shift;
        assert(threshold<=8);
        old_max=hi>={1'b0,q_axis} ? hi : {1'b0,q_axis};
        old_shift=0;
        for(int i=14;i<30;i++) if(old_max[i]) old_shift=5'(i-13);
        assert(shift==old_shift) else $fatal(1,"wide shift diverged from square domain");
    end
    always_ff @(posedge clk) if(!reset) begin
        if(in_valid && in_ready) begin
            q_token<={mate_q[1][28:0],mate_q[0][28:0]};
            q_rescued[0]<=rescue_axis;
        end
        if(advance && busy && step==0) q_rescued[1]<=rescue_axis;
        if(busy) assert(resident_q[0]==(q_token[0]>>q_rescued[0]));
        if(busy && step!=0) assert(resident_q[1]==(q_token[1]>>q_rescued[1]));
        if(advance && rescue_axis && ((in_valid && in_ready) || (busy && step==0))) begin
            assert(32'(before_n0)*2==uv_n0 && 32'(before_n1)*2==uv_n1);
            assert({1'b0,store_q,1'b0}==31'($unsigned(axis_q)));
            assert(!direct_five || !front_x);
        end
    end
`endif
endmodule

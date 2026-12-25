module narrow_vote_pipe #(parameter bit PREPARED_Q=0, CAP_RESULT=0) (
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
    end
    wire front_x=!busy || step==2'd3;
    logic signed [14:0] hold_u,hold_v;
    logic [35:0] hold_coeff;
    // Wide inputs use q[19] as the valid bit. Opaque 128-wide
    // textures with two or more UV shift bits can also supply q[20].
    wire [19:0] issue_q={wide_enable && q[20],scaled_q[18:0]};
    logic [19:0] hold_scaled;
    logic hold_half,hold_en,hold_side;
    logic [1:0] hold_uv_adjust;
    wire signed [14:0] front_u=front_x?u10:hold_u,front_v=front_x?v10:hold_v;
    wire [35:0] front_coeff=front_x?coeff[71:36]:hold_coeff;
    wire [19:0] front_scaled=front_x?issue_q:hold_scaled;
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
    // At 64 texels the first two bits cancel the size bias. A
    // third bit doubles the footprint by halving mate Q exactly.
    wire third_bit = width_six && (&uv_adjust[1:0]);
    wire [1:0] issue_uv_adjust = (direct_five || width_six || finer) ?
                                 {1'b0,third_bit} : uv_adjust[1:0];
    wire [1:0] active_uv_adjust=front_x ? issue_uv_adjust : hold_uv_adjust;
    logic signed [26:0] prod_u,prod_v;
    logic [23:0] coeff_d;
    logic [28:0] q_d;
    logic denom_ok;
    wire signed [28:0] n0=(29'($signed(coeff_d[23:12]))<<<10)-29'(prod_u);
    wire signed [28:0] n1=(29'($signed(coeff_d[11:0]))<<<10)-29'(prod_v);
    // Both vote orders store 22-bit unsigned magnitudes. Normalize
    // both out of the full representable magnitude range and still
    // reject the asymmetric two's-complement endpoint -2^22.
    function automatic logic fits(input logic [28:0] n);
        return (n[28:22]=={7{n[28]}}) && (!n[28] || (|n[21:0]));
    endfunction
    function automatic logic [21:0] mag(input logic [28:0] n);
        return 22'(n[28] ? -n : n);
    endfunction
    // Centered UVs divide both numerators by 2^p. Divide the mate
    // denominator by the same factor before the range check. Q and
    // its signed gradient have ten implicit zero bits, so all four
    // shifts are exact, even after changing the 128-texel scale.
    wire signed [21:0] at_q=$signed({2'b0,front_scaled});
    wire signed [21:0] grad=22'(cq);
    wire signed [21:0] mate=at_q+(front_en ? (front_side?-grad:grad) : 22'sd0);
    wire [2:0] q_shift=3'(active_uv_adjust)+3'(!front_half);
    wire signed [32:0] axis_q=$signed({mate,11'b0})>>>q_shift;
    wire mate_q_valid=!(|axis_q[32:29]) && axis_q!=0;
    wire axis_ok=fits(n0) && fits(n1) && denom_ok;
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
    wire [28:0] store_q=q_d;
    wire [21:0] store_mag0=mag(n0);
    wire [21:0] store_mag1=mag(n1);
    // Legacy slots are X upper, Y upper, X lower, Y lower. The wide
    // mode uses X low, X high, Y low, Y high, still on four slots.
    logic issue_possible;
    logic x_issue;
    logic y_issue;
    logic axis_valid;
    logic [1:0] axis_step;
    logic [3:0] next_base;
    logic next_wide_mode;
    logic next_wide_cap_eight;
    logic next_wide_cap_five;
    logic next_wide_cap_six;
    logic [1:0] next_wide_origin_bias;
    wire axis = wide_mode ? axis_step[1] : axis_step[0];
    wire [21:0] raw_mag_a = axis ? mags[2] : mags[0];
    wire [21:0] raw_mag_b = axis ? mags[3] : mags[1];
    wire [28:0] raw_q_axis = resident_q[axis];
    wire [21:0] raw_either_mag = raw_mag_a | raw_mag_b;
    logic [4:0] raw_mag_msb, raw_q_msb;
    always_comb begin
        raw_mag_msb=0; raw_q_msb=0;
        for(int i=1;i<22;i++) if(raw_either_mag[i]) raw_mag_msb=5'(i);
        for(int i=1;i<29;i++) if(raw_q_axis[i]) raw_q_msb=5'(i);
    end
    wire current_possible=axis_step==0 ? possible : both_possible;
    wire output_possible=current_possible && (!wide_mode ||
        (resident_q[0]!=0 && (axis_step==0 || resident_q[1]!=0)));
    logic [21:0] mag_a;
    logic [21:0] mag_b;
    logic [28:0] q_axis;
    logic [4:0] mag_msb;
    logic [4:0] q_msb;
    logic [1:0] msb_step;
    logic [3:0] msb_cap;
    logic msb_wide_mode;
    logic [1:0] msb_wide_origin_bias;
    logic [3:0] msb_base;
    logic msb_valid;
    logic msb_possible;
    logic msb_output;
    wire [21:0] either_mag=mag_a|mag_b;
    wire signed [5:0] seed=$signed({1'b0,mag_msb})-$signed({1'b0,q_msb})+6'sd7-$signed({4'd0,msb_wide_origin_bias});
    wire signed [5:0] probe_t=seed+$signed({5'b00000,msb_step[0]});
    wire active_wide_probe=(|either_mag) && (probe_t>=0) && (probe_t<$signed({2'b00,msb_cap}));
    wire [3:0] legacy_threshold=msb_step[1] ? msb_base-1'b1 : msb_base;
    wire [3:0] threshold=msb_wide_mode ? (active_wide_probe ? probe_t[3:0]+4'(msb_wide_origin_bias) : 4'd0) : legacy_threshold;
    wire threshold_valid=msb_wide_mode ? active_wide_probe : threshold<=8;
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
    wire [4:0] scaled_mag_msb=mag_msb + (5'd8-{1'b0,threshold});
    wire [4:0] legacy_top=((|either_mag) && scaled_mag_msb>q_msb) ? scaled_mag_msb : q_msb;
    wire [4:0] wide_top=q_msb+5'(!msb_step[0]);
    wire [4:0] top=msb_wide_mode ? wide_top : legacy_top;
    // Legacy out-of-range slots have no vote. Both modes use the same
    // normalization as the normalized max for every actual vote.
    wire [4:0] shift=(threshold_valid && top>5'd13) ? top-5'd13 : 5'd0;
    logic [1:0] vote;
    wire slot_possible=msb_possible && q_axis!=0 && threshold_valid;

    logic [21:0] leg_a;
    logic [21:0] leg_b;
    logic [21:0] leg_q;
    logic [3:0] leg_threshold;
    logic [4:0] leg_shift;
    logic scale_valid;
    logic scale_possible;
    logic scale_vote;
    logic scale_wide;
    logic [1:0] scale_tag;
    logic [3:0] scale_base;
    logic [3:0] scale_lo;
    logic [3:0] scale_hi;
    logic [3:0] scale_seed_low;
    logic [3:0] scale_seed_high;
    // Express the upper bound as two unsorted linear forms. With
    // Q divisible by 128 the RHS coefficient fits 16 bits for t<=8.
    // The lower bound 64*hi >= 91*Q already implies square raise,
    // even after truncation to 14 bits (one leading bit at bit 13).
    wire [15:0] coefficient = 16'd181 << leg_threshold;
    (* multstyle="dsp" *) wire [37:0] limit_product = leg_q*coefficient;
    logic [37:0] limit_1;
    logic [23:0] ab_1, ba_1;
    logic drop_2;
    wire drop_1 = (|limit_1[37:31]) ||
                  ({ab_1,7'b0}<limit_1[30:0] && {ba_1,7'b0}<limit_1[30:0]);

    // Three independently rounded slices, with a shared one-hot scale
    // for the two legs. The largest slice is max(29,28)-13+8=24.
    // Register the combined bit position before the one-hot DSP scale.
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic [4:0] slice;
    wire [24:0] leg_scale = 25'h1000000 >> slice;
    wire [16:0] q_scale = 17'h10000 >> leg_shift;
    (* multstyle="dsp" *) wire [46:0] product_a = leg_a * leg_scale;
    (* multstyle="dsp" *) wire [46:0] product_b = leg_b * leg_scale;
    (* multstyle="dsp" *) wire [38:0] product_q = leg_q * q_scale;
    wire [13:0] scaled_a = product_a[29:16];
    wire [13:0] scaled_b = product_b[29:16];
    wire [13:0] scaled_q_axis = product_q[22:9];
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
        vote=2;
        if(valid_vote_2) begin
            if(drop_2) vote=0;
            else if(raising) vote=1;
            else if(falling) vote=0;
        end
    end
    always_comb begin
        axis_low=tag_2[0] ? prev_low : seed_low_2;
        axis_high=tag_2[0] ? prev_high : seed_high_2;
        if(vote==1 && bound_hi_2>axis_low) axis_low=bound_hi_2;
        if(vote==0 && bound_lo_2<axis_high) axis_high=bound_lo_2;
    end
    function automatic logic [3:0] bounded(input logic [3:0] level);
        return CAP_RESULT && level>wide_cap ? wide_cap : level;
    endfunction
    always_ff @(posedge clk) begin
        if(reset) begin
            busy<=0; step<=0; x_issue<=0; y_issue<=0; axis_valid<=0; msb_valid<=0; scale_valid<=0; valid_1<=0; valid_2<=0; out_valid<=0;
            wide_exact<=0; wide_retry<=0;
        end else if(advance) begin
            x_issue <= in_valid && in_ready;
            y_issue <= busy && step==0;
            prod_u <= gu;
            prod_v <= gv;
            coeff_d <= front_coeff[35:12];
            q_d <= axis_q[28:0];
            denom_ok <= !front_en || mate_q_valid;
            if(x_issue) begin
                resident_q[0]<=store_q;
                mags[0]<=store_mag0;mags[1]<=store_mag1;
                possible<=issue_possible && axis_ok;
            end
            if(y_issue) begin
                resident_q[1]<=store_q;
                mags[2]<=store_mag0;mags[3]<=store_mag1;
                both_possible<=possible && axis_ok;
            end
            if(in_valid && in_ready) begin
                busy<=1;
                step<=0;
                next_base<=affine;
                next_wide_mode<=wide_cap_valid;
                next_wide_cap_eight<=wide_cap==8;
                next_wide_cap_five<=wide_cap==5;
                next_wide_cap_six<=wide_cap==6;
                // Relative to 256 texels, 32 and 64 texels subtract three
                // and two binary orders. A common shift of the coordinates
                // restores that many orders at the threshold instead of
                // widening the stored numerators.
                next_wide_origin_bias<=direct_five ? ~uv_adjust[1:0] :
                                  width_six ? (third_bit ? 2'd0 : 2'd2-uv_adjust[1:0]) :
                                  finer ? 2'd0-uv_adjust[1:0] : 2'd0;
                issue_possible<=((PREPARED_Q || wide_enable) ? q[19] : q!=0) && !(|scaled_q[36:19]) &&
                          (!half_texture || issue_uv_adjust!=0 || !scaled_q[18]) &&
                          (!issue_q[19] || (wide_cap==7 && half_texture && mate_enable && issue_uv_adjust[1])) &&
                          (wide_cap_valid ? affine<=wide_cap : affine<=7) &&
                          (!finer || (wide_enable && wide_cap==7 && half_texture && mate_enable && uv_adjust[1])) &&
                          (!width_six || (!half_texture && mate_enable));
                hold_u<=u10;hold_v<=v10;hold_coeff<=coeff[35:0];
                hold_scaled<=issue_q;hold_half<=half_texture;
                hold_en<=mate_enable;hold_side<=mate_parity[1];
                hold_uv_adjust<=issue_uv_adjust;
            end else if(busy) begin
                step<=step+1'b1;
                if(step==3) busy<=0;
            end
            axis_valid <= busy;
            axis_step <= step;
            base <= next_base;
            wide_mode <= next_wide_mode;
            wide_cap_eight <= next_wide_cap_eight;
            wide_cap_five <= next_wide_cap_five;
            wide_cap_six <= next_wide_cap_six;
            wide_origin_bias <= next_wide_origin_bias;
            mag_a <= raw_mag_a;
            mag_b <= raw_mag_b;
            q_axis <= raw_q_axis;
            mag_msb <= raw_mag_msb;
            q_msb <= raw_q_msb;
            msb_step <= axis_step;
            msb_cap <= cap;
            msb_wide_mode <= wide_mode;
            msb_wide_origin_bias <= wide_origin_bias;
            msb_base <= base;
            msb_valid <= axis_valid;
            msb_possible <= current_possible;
            msb_output <= output_possible;
            leg_a <= mag_a;
            leg_b <= mag_b;
            leg_q <= q_axis[28:7];
            leg_threshold <= threshold;
            leg_shift <= shift;
            slice <= shift + {1'b0,threshold};
            scale_valid <= msb_valid;
            scale_possible <= msb_output;
            scale_vote <= slot_possible;
            scale_wide <= msb_wide_mode;
            scale_tag <= msb_step;
            scale_base <= msb_base;
            scale_lo <= clip_level(probe_t,msb_cap);
            scale_hi <= clip_level(probe_t+6'sd1,msb_cap);
            scale_seed_low <= (|either_mag) ? clip_level(seed,msb_cap) : 4'd0;
            scale_seed_high <= (|either_mag) ? clip_level(seed+6'sd2,msb_cap) : 4'd0;
            valid_1<=scale_valid; valid_2<=valid_1;
            token_possible_1<=scale_possible;token_possible_2<=token_possible_1;
            wide_1<=scale_wide; wide_2<=wide_1;
            seed_low_1<=scale_seed_low;
            seed_high_1<=scale_seed_high;
            seed_low_2<=seed_low_1; seed_high_2<=seed_high_1;
            bound_lo_1<=scale_lo;
            bound_hi_1<=scale_hi;
            bound_lo_2<=bound_lo_1; bound_hi_2<=bound_hi_1;
            tag_1<=scale_tag; tag_2<=tag_1;
            base_1<=scale_base; base_2<=base_1;
            out_valid<=valid_2 && tag_2==3;
            if(valid_2 && wide_2) case(tag_2)
                0,2: begin prev_low<=axis_low; prev_high<=axis_high; end
                1: begin x_low<=axis_low; x_high<=axis_high; end
                3: begin
                    wide_exact<=token_possible_2 && pair_low==pair_high;
                    wide_retry<=token_possible_2 && pair_low!=pair_high &&
                                (base_2<pair_low || base_2>pair_high);
                    result<=bounded(token_possible_2 && pair_low==pair_high ? pair_low : base_2);
                end
            endcase
            else if(valid_2) case(tag_2)
                0: begin upper_any<=vote==1; upper_zero<=vote==0; end
                1: begin upper_any<=upper_any || vote==1; upper_zero<=upper_zero && vote==0; end
                2: lower_zero<=vote==0;
                3: begin
                    wide_exact<=0; wide_retry<=0;
                    if(!token_possible_2) result<=bounded(base_2);
                    else if(upper_any) result<=bounded(base_2+1'b1);
                    else if(base_2!=0 && upper_zero && lower_zero && vote==0) result<=bounded(base_2-1'b1);
                    else result<=bounded(base_2);
                end
            endcase
        end
        if(advance) begin
            norm_a<=scaled_a; norm_b<=scaled_b; norm_q<=scaled_q_axis;
            limit_1<=limit_product;
            ab_1<={1'b0,leg_a,1'b0}+24'(leg_b);
            ba_1<={1'b0,leg_b,1'b0}+24'(leg_a);
            drop_2<=drop_1;
            valid_vote_1<=scale_vote;valid_vote_2<=valid_vote_1;
            inexact_1<=leg_shift!=0;inexact_2<=inexact_1;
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
        wire signed [39:0] at=$signed({20'b0,issue_q})<<<(half_texture ? 11 : 10);
        assign mate_q[d]=at+(mate_enable ? (mate_parity[d] ? -g : g) : 40'sd0);
    end
    // Ownership is checked against the unscaled mate by the sampler.
    // Independently check the two stored denominators after UV scaling.
    logic [1:0][28:0] q_token, stored_token, stored_q;
    logic [1:0] stored_uv;
    logic [1:0][39:0] input_q;
    // The bounds and squared products above fit without truncation.
    always_ff @(posedge clk) if (!reset && valid_2 && valid_vote_2) begin
        assert(uncertain_hr_2[30:16]==0 && uncertain_q_2[30:16]==0);
        assert(norm2[30:29]==0 && twice_q[30:29]==0);
    end
    wire [28:0] check_q={leg_q,7'b0};
    wire [29:0] ax=30'(leg_a)<<(4'd8-leg_threshold);
    wire [29:0] bx=30'(leg_b)<<(4'd8-leg_threshold);
    wire [29:0] hi=ax>=bx?ax:bx;
    wire [29:0] lo=ax>=bx?bx:ax;
    logic ref_raise_1,ref_raise_2,ref_drop_1,ref_drop_2;
    always_ff @(posedge clk) if (!reset && advance) begin
        ref_raise_1<=38'(hi)*64 >= 38'(check_q)*91;
        ref_drop_1<=39'(hi)*128+39'(lo)*64 < 39'(check_q)*181;
        ref_raise_2<=ref_raise_1;
        ref_drop_2<=ref_drop_1;
        if(valid_2 && valid_vote_2) begin
            assert(ref_drop_2==drop_2);
            assert(!ref_raise_2 || vote==1);
        end
    end
    always_ff @(posedge clk) if(!reset && advance && msb_valid && slot_possible) assert(q_axis[6:0]==0);
    // Independent original normalization check while a vote is live.
    always_ff @(posedge clk) if(!reset && advance && scale_valid && scale_vote) begin
        logic [29:0] old_max;
        logic [4:0] old_shift;
        assert(leg_threshold<=8);
        assert(scaled_a==14'(ax>>leg_shift) && scaled_b==14'(bx>>leg_shift));
        assert(scaled_q_axis==14'(check_q>>leg_shift));
        assert(slice<=24 && leg_shift<=16);
        old_max=hi>={1'b0,check_q} ? hi : {1'b0,check_q};
        old_shift=0;
        for(int i=14;i<30;i++) if(old_max[i]) old_shift=5'(i-13);
        assert(leg_shift==old_shift) else $fatal(1,"wide leg_shift diverged from square domain");
    end
    always_ff @(posedge clk) if(!reset) begin
        if(in_valid && in_ready) begin
            input_q<=mate_q; q_token<={mate_q[1][28:0],mate_q[0][28:0]};
        end
        if (advance && x_issue) begin
            stored_uv<=hold_uv_adjust; stored_q<=q_token;
            for (int d=0;d<2;d++)
                stored_token[d]<=29'($signed(input_q[d])>>>hold_uv_adjust);
        end
        for (int d=0;d<2;d++) if (axis_valid && (d==0 || axis_step!=0)) begin
            assert(resident_q[d]==stored_token[d]);
            assert((resident_q[d]<<stored_uv)==stored_q[d]);
        end
        if(advance && ((in_valid && in_ready) || (busy && step==0))) begin
            assert((axis_q<<<active_uv_adjust)==(33'(mate)<<<(front_half ? 11 : 10)));
            assert(mate_q_valid==(axis_q>0 && axis_q<33'sh20000000));
        end
    end
`endif
endmodule

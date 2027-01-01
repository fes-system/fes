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
    // Every token takes four slots: X, Y, X, Y. The first two test the
    // upper threshold (or the first wide probe), the last two the lower
    // threshold (or the next probe). Each slot forms its own axis again,
    // so no axis has to be stored. Slot 0 reads the inputs and slots 1-3
    // read the held token.
    logic held;
    logic [1:0] step;
    // One bit follows slot 3 to the result. Slots stay adjacent, so all
    // other stages are placed relative to it.
    logic [4:0] last;
    assign in_ready = !reset && advance && !held;

    logic signed [14:0] hold_u,hold_v;
    logic [19:0] hold_scaled;
    logic [35:0] hold_x,hold_y;
    logic hold_en;
    logic [1:0] hold_parity;
    logic [2:0] hold_shift;
    // The hold mux and the rounding share one adder. A held value has
    // already been rounded.
    wire signed [14:0] front_u=(held ? hold_u : 15'(u>>>4))+$signed({14'd0,!held && u[3]});
    wire signed [14:0] front_v=(held ? hold_v : 15'(v>>>4))+$signed({14'd0,!held && v[3]});
    // Place the requested exponent in one unsigned shift by appending
    // eight low zeroes plus one rounding guard. Negative shifts are exact
    // and positive ones still add half before dropping fractional bits.
    // Prepared and wide inputs are already in place, which is distance 8.
    wire placed = PREPARED_Q || wide_enable;
    wire [3:0] q_distance = placed ? 4'd8 : {~exponent[3],exponent[2:0]};
    wire [37:0] q_window = 38'({q,9'd0} >> q_distance);
    // Wide inputs use q[19] as the valid bit. Opaque 128-wide
    // textures with two or more UV shift bits can also supply q[20].
    // Otherwise bit 19 is the carry of a rounding overflow.
    wire [19:0] front_scaled=(held ? hold_scaled : {wide_enable && q[20],q_window[19:1]})+
                             20'(!held && q_window[0]);
    wire scale_over = !placed && |q_window[37:20];
    wire front_en=held ? hold_en : mate_enable;
    wire front_side=held ? hold_parity[!step[0]] : mate_parity[0];
    wire signed [11:0] cq=held ? (step[0] ? hold_x[11:0] : hold_y[11:0]) : coeff[47:36];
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
    wire [2:0] issue_shift=3'(issue_uv_adjust)+3'(!half_texture);
    // Centered UVs divide both numerators by 2^p. Divide the mate
    // denominator by the same factor before the range check. Q and
    // its signed gradient have ten implicit zero bits, so all four
    // shifts are exact, even after changing the 128-texel scale.
    wire signed [21:0] at_q=$signed({2'b0,front_scaled});
    wire signed [21:0] grad=22'(cq);
    wire [21:0] adjusted = front_en ? grad ^ {22{front_side}} : 22'd0;
    wire [22:0] mate_sum = {at_q,1'b1} + {adjusted,front_en && front_side};
    wire unused_mate = mate_sum[0];
    wire signed [21:0] mate = mate_sum[22:1];

    // Token terms, stable from slot 0 of the next stage to its slot 3.
    logic issue_possible;
    logic [3:0] next_base,next_cap;
    logic next_wide_mode;
    logic [1:0] next_wide_origin_bias;

    // Second stage: position errors and the scaled denominator. Only
    // magnitudes are used, so the order of the difference is free, and
    // subtracting from the product leaves its low ten bits alone.
    logic signed [26:0] prod_u,prod_v;
    logic signed [21:0] registered_mate;
    wire signed [11:0] at_u=step[0] ? hold_y[35:24] : hold_x[35:24];
    wire signed [11:0] at_v=step[0] ? hold_y[23:12] : hold_x[23:12];
    wire [26:0] delta_u={17'(prod_u>>>10)-17'(at_u),prod_u[9:0]};
    wire [26:0] delta_v={17'(prod_v>>>10)-17'(at_v),prod_v[9:0]};
    // This admits -2^22, whose magnitude does not fit. The next stage
    // finds that single value as a carry.
    wire delta_fits=delta_u[26:22]=={5{delta_u[26]}} && delta_v[26:22]=={5{delta_v[26]}};
    // The net left shift is 7..11, so only the upper four shifts need a
    // multiplier. A nonnegative mate below 2^(18+shift) fits 22 bits.
    wire signed [5:0] q_scale_factor = $signed(6'd16 >> hold_shift);
    (* multstyle = "dsp" *) wire signed [25:0] q_mate_product =
        registered_mate*q_scale_factor;
    wire unused_product = |q_mate_product[25:22];
    wire mate_fits = !registered_mate[21] &&
                     !(registered_mate[20] && hold_shift<3) &&
                     !(registered_mate[19] && hold_shift<2) &&
                     !(registered_mate[18] && hold_shift==0);
    wire mate_zero = registered_mate==0;
    // A legacy token without a mate may have a zero denominator. That
    // axis then casts no vote. Any other token is rejected.
    wire axis_ok=delta_fits && (!hold_en || mate_fits) &&
                 !(mate_zero && (hold_en || next_wide_mode));
    logic possible,both_possible;
    logic signed [22:0] delta_a,delta_b;
    logic [21:0] q_slot;

    // Third stage: magnitudes and leading ones.
    wire [22:0] abs_a=(delta_a^{23{delta_a[22]}})+23'(delta_a[22]);
    wire [22:0] abs_b=(delta_b^{23{delta_b[22]}})+23'(delta_b[22]);
    wire [21:0] raw_either_mag=abs_a[21:0]|abs_b[21:0];
    logic [4:0] raw_mag_msb, raw_q_msb;
    always_comb begin
        raw_mag_msb=0; raw_q_msb=0;
        for(int i=1;i<22;i++) if(raw_either_mag[i]) raw_mag_msb=5'(i);
        for(int i=1;i<22;i++) if(q_slot[i]) raw_q_msb=5'(i);
    end
    logic [1:0] mag_over;

    // Fourth stage: thresholds. The denominator has seven more zero bits
    // than q_axis, so both leading ones are compared with that offset.
    logic [21:0] mag_a,mag_b,q_axis;
    logic [4:0] mag_msb,q_msb;
    logic [3:0] msb_cap,msb_base;
    logic msb_wide_mode;
    logic [1:0] msb_wide_origin_bias;
    wire lower=last[0] || last[1];
    wire some_mag=mag_msb!=0 || mag_a[0] || mag_b[0];
    wire signed [5:0] scaled_order=$signed({1'b0,mag_msb})-$signed({1'b0,q_msb})+$signed({5'd0,lower});
    wire signed [5:0] probe_t=scaled_order-$signed({4'd0,msb_wide_origin_bias});
    wire active_wide_probe=some_mag && (probe_t>=0) && (probe_t<$signed({2'b00,msb_cap}));
    wire [3:0] legacy_threshold=msb_base-4'(lower);
    wire [3:0] threshold=msb_wide_mode ? scaled_order[3:0] : legacy_threshold;
    wire threshold_valid=msb_wide_mode ? active_wide_probe : threshold<=8;
    // Each wide axis issues two adjacent probes, t and t+1. Store just
    // the clipped lower endpoint. The upper one is one more exactly when
    // the probe is active, and also the lower one of the next probe.
    wire [3:0] clipped_probe = active_wide_probe ? probe_t[3:0] :
        (some_mag && !probe_t[5] ? msb_cap : 4'd0);
    // Slots without a vote do not use their shift. For an active wide
    // probe this is the leading one of Q, plus one on the first probe.
    wire signed [5:0] scaled_mag_msb=$signed({1'b0,mag_msb})-$signed({2'b0,threshold})+6'sd1;
    wire signed [5:0] top=scaled_mag_msb>$signed({1'b0,q_msb}) ? scaled_mag_msb : $signed({1'b0,q_msb});
    wire [4:0] shift=top>6'sd6 ? top[4:0]-5'd6 : 5'd0;

    logic [21:0] leg_a,leg_b,leg_q;
    logic [3:0] leg_threshold;
    logic [4:0] leg_shift;
    logic scale_vote;
    logic [3:0] scale_lo;
    logic out_ok,out_wide;
    logic [3:0] out_base;
    // Express the upper bound as two unsorted linear forms. With
    // Q divisible by 128 the RHS coefficient fits 16 bits for t<=8.
    // The lower bound 64*hi >= 91*Q already implies square raise,
    // even after truncation to 14 bits (one leading bit at bit 13).
    wire [15:0] coefficient = 16'd181 << leg_threshold;
    (* multstyle="dsp" *) wire [37:0] limit_product = leg_q*coefficient;
    logic [37:0] limit_1;
    logic [23:0] ab_1,ba_1;
    logic drop_2;
    // Both forms are multiples of 128, so a nonzero rest only breaks a tie.
    wire [24:0] limit_128 = {limit_1[30:7],|limit_1[6:0]};
    wire drop_1 = (|limit_1[37:31]) ||
                  ({ab_1,1'b0}<limit_128 && {ba_1,1'b0}<limit_128);

    // Three independently rounded slices, with a shared one-hot scale
    // for the two legs. The largest slice is max(29,28)-13+8=24.
    wire [4:0] slice = leg_shift + {1'b0,leg_threshold};
    wire [24:0] leg_scale = 25'h1000000 >> slice;
    wire [16:0] q_scale = 17'h10000 >> leg_shift;
    (* multstyle="dsp" *) wire [46:0] product_a = leg_a * leg_scale;
    (* multstyle="dsp" *) wire [46:0] product_b = leg_b * leg_scale;
    (* multstyle="dsp" *) wire [38:0] product_q = leg_q * q_scale;
    wire [13:0] scaled_a = product_a[29:16];
    wire [13:0] scaled_b = product_b[29:16];
    wire [13:0] scaled_q_axis = product_q[22:9];
    logic valid_vote_1,valid_vote_2;
    logic inexact_1;
    logic [3:0] bound_lo_1,bound_lo_2;
    logic [13:0] norm_a,norm_b,norm_q;
    // Outward rounding corrections, zero for an exact slot.
    logic [15:0] err_hr,err_q;
    (* multstyle = "dsp" *) logic [27:0] aa,bb,qq;
    wire [30:0] norm2=31'(aa)+31'(bb);
    wire [30:0] twice_q=31'(qq)<<1;
    // Q and U/V square sums fit 29 unsigned bits. The common signed
    // residual fits 30; the two outward rounding corrections fit 16.
    wire signed [29:0] residual=$signed({1'b0,norm2[28:0]})-$signed({1'b0,twice_q[28:0]});
    // residual >= err_q and residual + err_hr < 0. Each correction only
    // needs the low half, next to the sign and the high half.
    wire below=residual[29];
    wire raise_carry,fall_carry;
    wire [15:0] unused_raise,unused_fall;
    assign {raise_carry,unused_raise}={1'b0,residual[15:0]}+{1'b0,~err_q}+17'd1;
    assign {fall_carry,unused_fall}={1'b0,residual[15:0]}+{1'b0,err_hr};
    wire raising=valid_vote_2 && !drop_2 && !below && ((|residual[28:16]) || raise_carry);
    wire falling=valid_vote_2 && (drop_2 || (below && (!(&residual[28:16]) || !fall_carry)));
    // Votes of the previous slots, latest first. The same axis is two back.
    logic [2:0] raised,fell;
    logic [1:0] lowered;
    logic [3:0] x_low,x_high;
    // On the second probe the high endpoint is the complete
    // ceiling for this axis. A first-probe drop already fixed the
    // ceiling at the first floor. A raise selects the current ceiling.
    // The vote is late, so each bit takes it as one input of a small
    // function of the floor, not through an adder.
    wire [3:0] floor_up={&bound_lo_2[2:0],&bound_lo_2[1:0],bound_lo_2[0],1'b1};
    wire [3:0] floor_down={~|bound_lo_2[2:0],~|bound_lo_2[1:0],~bound_lo_2[0],1'b1};
    wire [3:0] axis_low=bound_lo_2^(raising ? floor_up : floor_down&{4{lowered[1]}});
    wire [3:0] axis_high=bound_lo_2^(fell[1] ? floor_down : floor_up&{4{valid_vote_2 && !falling}});
    wire [3:0] pair_low=axis_low>x_low ? axis_low : x_low;
    wire [3:0] pair_high=axis_high>x_high ? axis_high : x_high;
    wire upper_any=raised[1] || raised[2];
    wire all_zero=falling && (&fell);
    always_ff @(posedge clk) begin
        if(reset) begin
            held<=0; step<=0; last<=0; out_valid<=0;
            wide_exact<=0; wide_retry<=0;
        end else if(advance) begin
            held<=held ? step!=2 : in_valid;
            step<=held ? step+1'b1 : 2'd0;
            last<={last[3:0],step==3};
            out_valid<=last[4];
            if(last[4]) begin
                wide_exact<=out_ok && out_wide && pair_low==pair_high;
                wide_retry<=out_ok && out_wide && pair_low!=pair_high &&
                            (out_base<pair_low || out_base>pair_high);
                if(!out_ok) result<=out_base;
                else if(out_wide) result<=pair_low==pair_high ? pair_low : out_base;
                else if(upper_any) result<=out_base+1'b1;
                else if(out_base!=0 && all_zero) result<=out_base-1'b1;
                else result<=out_base;
            end
        end
        if(advance) begin
            hold_u<=front_u; hold_v<=front_v; hold_scaled<=front_scaled;
            prod_u<=gu; prod_v<=gv; registered_mate<=mate;
            // Load whenever the slot is free. Only an accepted token is
            // followed into the later stages.
            if(!held) begin
                hold_x<=coeff[71:36]; hold_y<=coeff[35:0];
                hold_en<=mate_enable; hold_parity<=mate_parity; hold_shift<=issue_shift;
                next_base<=affine;
                next_wide_mode<=wide_cap_valid;
                next_cap<=wide_cap;
                // Relative to 256 texels, 32 and 64 texels subtract three
                // and two binary orders. A common shift of the coordinates
                // restores that many orders at the threshold instead of
                // widening the stored numerators.
                next_wide_origin_bias<=direct_five ? ~uv_adjust[1:0] :
                                  width_six ? (third_bit ? 2'd0 : 2'd2-uv_adjust[1:0]) :
                                  finer ? 2'd0-uv_adjust[1:0] : 2'd0;
                issue_possible<=(placed ? q[19] : q!=0) && !scale_over &&
                          (!half_texture || issue_uv_adjust!=0 || !front_scaled[18]) &&
                          (!front_scaled[19] || (wide_enable && wide_cap==7 && half_texture && mate_enable && issue_uv_adjust[1])) &&
                          (wide_cap_valid ? affine<=wide_cap : affine<=7) &&
                          (!finer || (wide_enable && wide_cap==7 && half_texture && mate_enable && uv_adjust[1])) &&
                          (!width_six || (!half_texture && mate_enable));
            end
            possible<=issue_possible && axis_ok;
            if(step==1) begin
                both_possible<=possible && axis_ok;
                msb_base<=next_base;
                msb_cap<=next_cap;
                msb_wide_mode<=next_wide_mode;
                msb_wide_origin_bias<=next_wide_origin_bias;
            end
            delta_a<=delta_u[22:0]; delta_b<=delta_v[22:0];
            q_slot<=q_mate_product[21:0];

            mag_a<=abs_a[21:0]; mag_b<=abs_b[21:0]; q_axis<=q_slot;
            mag_over<={mag_over[0],abs_a[22] || abs_b[22]};
            mag_msb<=raw_mag_msb; q_msb<=raw_q_msb;

            leg_a<=mag_a; leg_b<=mag_b; leg_q<=q_axis;
            leg_threshold<=threshold; leg_shift<=shift;
            scale_vote<=threshold_valid && (q_msb!=0 || q_axis[0]);
            scale_lo<=clipped_probe;
            if(last[1]) begin
                out_ok<=both_possible && mag_over==0;
                out_wide<=msb_wide_mode; out_base<=msb_base;
            end

            norm_a<=scaled_a; norm_b<=scaled_b; norm_q<=scaled_q_axis;
            limit_1<=limit_product;
            ab_1<={1'b0,leg_a,1'b0}+24'(leg_b); ba_1<={1'b0,leg_b,1'b0}+24'(leg_a);
            valid_vote_1<=scale_vote; inexact_1<=leg_shift!=0; bound_lo_1<=scale_lo;

            drop_2<=drop_1; valid_vote_2<=valid_vote_1; bound_lo_2<=bound_lo_1;
            aa<=norm_a*norm_a;bb<=norm_b*norm_b;qq<=norm_q*norm_q;
            err_hr<={15'(norm_a&{14{inexact_1}})+15'(norm_b&{14{inexact_1}})+15'(inexact_1),1'b0};
            err_q<=inexact_1 ? {norm_q,2'b10} : 16'd0;

            raised<={raised[1:0],raising}; fell<={fell[1:0],falling};
            lowered<={lowered[0],valid_vote_2 && !raising};
            x_low<=axis_low; x_high<=axis_high;
        end
    end
`ifdef VERILATOR
    wire front_live=held || (in_valid && in_ready);
    wire [2:0] front_shift=held ? hold_shift : issue_shift;
    wire signed [32:0] axis_q=$signed({mate,11'b0})>>>front_shift;
    wire mate_q_valid=!(|axis_q[32:29]) && axis_q!=0;
    wire [28:0] q_d={q_mate_product[21:0],7'd0};
    wire denom_ok=!hold_en || (mate_fits && !mate_zero);
    assert property (@(posedge clk) disable iff (reset)
        advance && front_live |=> q_d==$past(axis_q[28:0]) && denom_ok==$past(!front_en || mate_q_valid));
    // Existing sampler passive join expects both input-edge Qs. Keep that
    // oracle simulation-only, and check the actual staggered values.
    wire [1:0][39:0] mate_q;
    wire [19:0] issue_q=front_scaled;
    for(genvar d=0;d<2;d=d+1) begin : reference_den
        wire signed [39:0] g=40'($signed(coeff[(3-d*3)*12+:12])) <<<
                                                (half_texture ? 11 : 10);
        wire signed [39:0] at=$signed({20'b0,issue_q})<<<(half_texture ? 11 : 10);
        assign mate_q[d]=at+(mate_enable ? (mate_parity[d] ? -g : g) : 40'sd0);
    end
    // Slots of each stage that carry an accepted token whose terms are in
    // range. Stage 0 follows the front and stage 5 is the vote.
    logic [5:0] slot_live;
    logic [5:1] slot_possible;
    logic [1:0] slot_axis;
    logic [2:0] vote_past;
    always_ff @(posedge clk) begin
        if(reset) slot_live<=0;
        else if(advance) slot_live<={slot_live[4:0],front_live};
        if(advance) begin
            slot_possible<={slot_possible[4:1],issue_possible};
            slot_axis<={slot_axis[0],held && !step[0]};
            vote_past<={vote_past[1:0],last[4]};
        end
    end
    // Slot 3 is the only slot at step 3 and the only one at the result.
    always_ff @(posedge clk) if(!reset) begin
        assert(!last[4] || slot_live[5]);
        assert(held==(slot_live[0] && step!=3) && (step==0 || slot_live[0]));
        assert(!(last[4] && |vote_past) || !advance);
    end
    // Ownership is checked against the unscaled mate by the sampler.
    // Independently check both denominators after UV scaling, on both
    // slots of their axis.
    logic [1:0][28:0] q_token, stored_token, stored_q;
    logic [1:0] token_uv, stored_uv;
    logic [1:0][39:0] input_q;
    // The bounds and squared products above fit without truncation.
    always_ff @(posedge clk) if (!reset && slot_live[5] && slot_possible[5] && valid_vote_2)
        assert(norm2[30:29]==0 && twice_q[30:29]==0);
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
        if(slot_live[5] && slot_possible[5] && valid_vote_2) begin
            assert(ref_drop_2==drop_2);
            assert(!ref_raise_2 || raising);
        end
    end
    // Independent original normalization check while a vote is live.
    always_ff @(posedge clk) if(!reset && advance && slot_live[3] && slot_possible[3] && scale_vote) begin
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
            token_uv<=issue_uv_adjust;
        end
        if (advance && step==0 && held) begin
            stored_uv<=token_uv; stored_q<=q_token;
            for (int d=0;d<2;d++)
                stored_token[d]<=29'($signed(input_q[d])>>>token_uv);
        end
        if (slot_live[1]) begin
            assert({q_slot,7'd0}==stored_token[slot_axis[1]]);
            assert(({q_slot,7'd0}<<stored_uv)==stored_q[slot_axis[1]]);
        end
    end
`endif
endmodule

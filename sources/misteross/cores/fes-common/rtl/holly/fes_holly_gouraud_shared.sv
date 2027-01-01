// Two fragment contexts share the textured channel-pair pipeline.
// Untextured color uses the head context and the exact stock recurrence.
module fes_holly_gouraud_shared #(parameter bit TEXTURED_PAIRS = 1)(
    input logic clk, reset, cancel, in_valid, tex, out_take, slot_in, slot_out,
    input logic [34:0] area,
    input logic [104:0] weights,
    input logic [191:0] channels,
    output logic in_ready, out_valid, out_zero,
    output logic [63:0] result
);
    // The projected sampler owns its own color pipeline. Its companion
    // untextured engine never launches a channel pair into FILL.
    wire textured = TEXTURED_PAIRS && tex;
    typedef enum logic [1:0] {IDLE, FILL, U_DRAW, DONE} state_t;
    state_t state[2];
    logic [104:0] held_weights[2];
    logic [34:0] denominator[2];
    logic [3:0] pending_pairs[2];
    logic [1:0] last_pair[2];
    logic u_group;
    logic [2:0] u_bit;
    logic [2:0] tag0,tag1,tag2,tag3,tag4,tag5;
    logic [63:0] slot_result[2];
    logic [1:0] slot_zero;
    logic v0,v1,v2,v3,v4,v5;
    logic [11:0] reciprocal[2];
    logic [11:0] seed_q;
    logic seed_slot, seed_valid;
    logic lookup_slot, lookup_valid;
    logic [1:0] normalization[2];
    logic [33:0] num [2];
    logic [67:0] scratch_q;
    // Dot groups use one 1R/1W synchronous scratch. Distinct in-flight
    // tags prevent a same-address read/write; no RDW mode is relied on.
    (* ram_style="block", ramstyle="M20K, no_rw_check" *) logic [67:0] scratch [8];
    wire [25:0] normalized_total =
        {2'b0,weights[23:0]} + {2'b0,weights[35+:24]} + {2'b0,weights[70+:24]};
    // Use the accepted context, keeping the live scheduler and weight
    // sum off the M20K address. A same-edge slot reuse reads the old sum.
    wire [25:0] lookup_total = denominator[lookup_slot][25:0];
    wire [1:0] normal_shift = lookup_total[25] ? 2'd0 : lookup_total[24] ? 2'd1 : 2'd2;
    wire [8:0] color_bin = 9'((lookup_total << normal_shift) >> 16);
    (* ram_style="block", ramstyle="M20K" *) logic [11:0] color_seeds [512];
    initial $readmemh("color-seeds.hex", color_seeds);
    // A draining result still belongs to the old token up to this edge.
    // The following divider launch may reuse the same owner without a bubble.
    assign in_ready = !reset && !cancel && (state[slot_in] == IDLE ||
                      (slot_in == slot_out && state[slot_in] == DONE && out_take));
    assign out_valid = !reset && !cancel && state[slot_out] == DONE;
    assign result = slot_result[slot_out];
    assign out_zero = slot_zero[slot_out];
    wire launch = in_valid && in_ready;
    // A nonzero weighted average of an identical channel is exact. Keep
    // vertex zero's value for pairs shared by all three vertices and send
    // only varying pairs through the reciprocal lanes.
    wire [63:0] color_diff = (channels[63:0] ^ channels[127:64]) |
                             (channels[63:0] ^ channels[191:128]);
    wire [3:0] varying_pairs;
    for (genvar pair=0; pair<4; ++pair) begin : varying_channel
        assign varying_pairs[pair] = |color_diff[16*pair+:16];
    end
    wire first_pending = state[slot_out] == FILL && (|pending_pairs[slot_out]);
    wire issue_slot = first_pending ? slot_out : !slot_out;
    wire [3:0] issue_mask = pending_pairs[issue_slot];
    wire [1:0] issue_pair = issue_mask[0] ? 2'd0 : issue_mask[1] ? 2'd1 :
                            issue_mask[2] ? 2'd2 : 2'd3;
    wire issue = TEXTURED_PAIRS && state[issue_slot] == FILL && (|issue_mask);
    wire table_write = v2 && !reset && !cancel;
    wire table_read = v4 && !reset && !cancel;
    always_ff @(posedge clk) begin
        // Earliest issue is launch + 1. ROM at +1 and slot update at +2
        // precede the first v2 product at +4, without stalling either slot.
        lookup_valid <= !reset && !cancel && launch && textured;
        if (launch && textured) lookup_slot <= slot_in;
        seed_valid <= !reset && !cancel && lookup_valid;
        if (lookup_valid && !reset && !cancel) begin
            seed_q <= color_seeds[color_bin];
            seed_slot <= lookup_slot;
            normalization[lookup_slot] <= normal_shift;
        end
        if (seed_valid && !reset && !cancel)
            reciprocal[seed_slot] <= seed_q;
        if (table_write) scratch[tag2] <= {num[1],num[0]};
        if (table_read) scratch_q <= scratch[tag4];
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || cancel)
        launch && !TEXTURED_PAIRS |-> !tex);
    assert property (@(posedge clk) disable iff (reset || cancel)
        table_write && table_read |-> tag2 != tag4);
    assert property (@(posedge clk) disable iff (reset || cancel)
        out_valid && !out_take |=> out_valid && $stable({out_zero,result}));
    // Untextured channels share the remainder and quotient until completion.
    assert property (@(posedge clk) disable iff (reset || cancel)
        (state[slot_out]==U_DRAW) && !(&u_bit) && !out_take |=> $stable(slot_out));
    assert property (@(posedge clk) disable iff (reset || cancel)
        launch && !textured |-> state[!slot_in] != U_DRAW);
`endif
    logic [7:0] shade [2];
    logic [7:0] uresult [2];
    for (genvar l=0;l<2;l++) begin : lane
        wire [2:0] channel_id = {issue_pair,1'(l)};
        wire [1:0] u_channel = {u_group,1'(l)};
        wire [2:0] u_bit_offset = 3'd7-u_bit;
        (* multstyle = "dsp" *) logic [31:0] history [3];
        logic [32:0] pair;
        logic [31:0] tail;
        wire [34:0] u_operand [3];
        for (genvar z=0;z<3;z++) begin : vertex
            wire [7:0] c = channels[z*64+8*channel_id+:8];
            wire [7:0] u_c = channels[z*64+8*u_channel+:8];
            assign u_operand[z] = u_c[u_bit_offset] ? held_weights[slot_out][z*35+:35] : 35'd0;
            always_ff @(posedge clk) if (issue) history[z] <= c * held_weights[issue_slot][z*35+:24];
        end
        logic [25:0] estimate_product;
        logic [7:0] estimate, estimate_fix;
        wire [8:0] next_estimate = {1'b0,estimate} + 9'd1;
        (* multstyle = "dsp" *) logic [33:0] threshold;
        always_ff @(posedge clk) begin
            if (v0) begin pair <= {1'b0,history[0]} + {1'b0,history[1]}; tail <= history[2]; end
            if (v1) num[l] <= {1'b0,pair} + {2'b0,tail};
            if (v2) estimate_product <= num[l][33:20] * reciprocal[tag2[2]];
            if (v3) begin
                case (normalization[tag3[2]])
                    2'd0: estimate<=estimate_product[24:17];
                    2'd1: estimate<=estimate_product[23:16];
                    default: estimate<=estimate_product[22:15];
                endcase
            end
            if (v4) begin
                threshold <= next_estimate * denominator[tag4[2]][25:0];
                estimate_fix <= estimate;
            end
        end
        assign shade[l] = estimate_fix + 8'(scratch_q[34*l+:34] >= threshold);
        logic [34:0] rem_q;
        logic [6:0] quotient;
        wire [36:0] subtotal = (u_bit==0 ? 37'b0 : {1'b0,rem_q,1'b0}) +
             {2'b0,u_operand[0]} + {2'b0,u_operand[1]} + {2'b0,u_operand[2]};
        wire [37:0] diff0 = {1'b0,subtotal} - {3'b0,denominator[slot_out]};
        wire [37:0] diff1 = {1'b0,subtotal} - {2'b0,denominator[slot_out],1'b0};
        wire [3:0] unused_overflow = {diff0[36:35],diff1[36:35]};
        wire [1:0] digit = !diff1[37] ? 2'd2 : !diff0[37] ? 2'd1 : 2'd0;
        // Eight modular updates discard any prior channel's quotient bits.
        // Match stock even for over-area weights and a wrapped 37-bit sum.
        assign uresult[l] = {quotient,1'b0} + 8'(digit);
        always_ff @(posedge clk) if(state[slot_out]==U_DRAW) begin
            rem_q <= digit==2 ? diff1[34:0] : digit==1 ? diff0[34:0] : subtotal[34:0];
            quotient <= uresult[l][6:0];
        end
    end
    // The pair is tagged with its context all the way through correction.
    // The owner retains reciprocal, denominator and result until retirement.
    always_ff @(posedge clk) begin
        if (reset || cancel) begin
            state[0]<=IDLE; state[1]<=IDLE;
            {v5,v4,v3,v2,v1,v0}<='0;
        end else begin
            {v5,v4,v3,v2,v1,v0}<={v4,v3,v2,v1,v0,issue};
            if (issue) begin
                pending_pairs[issue_slot][issue_pair]<=0;
                tag0<={issue_slot,issue_pair};
            end
            if (v0) tag1<=tag0;
            if (v1) tag2<=tag1;
            if (v2) tag3<=tag2;
            if (v3) tag4<=tag3;
            if (v4) tag5<=tag4;
            if (TEXTURED_PAIRS && v5) begin
                slot_result[tag5[2]][16*tag5[1:0]+:16]<={shade[1],shade[0]};
                if (tag5[1:0]==last_pair[tag5[2]]) state[tag5[2]]<=DONE;
            end
            if (state[slot_out] == U_DRAW) begin
                u_bit<=u_bit+1'b1;
                if (&u_bit) begin
                    if (!u_group) begin
                        slot_result[slot_out][15:0]<={uresult[1],uresult[0]};
                        u_group<=1;
                    end else begin
                        slot_result[slot_out][31:16]<={uresult[1],uresult[0]};
                        state[slot_out]<=DONE;
                    end
                end
            end
            if (out_take) state[slot_out]<=IDLE;
            if (launch) begin
                held_weights[slot_in]<=weights;
                if (!textured) begin u_group<=0;u_bit<=0;end
                pending_pairs[slot_in]<=varying_pairs;
                last_pair[slot_in]<=varying_pairs[3] ? 2'd3 : varying_pairs[2] ? 2'd2 :
                                    varying_pairs[1] ? 2'd1 : 2'd0;
                denominator[slot_in]<=textured ? {9'b0,normalized_total} : area;
                slot_zero[slot_in]<=textured && normalized_total==0;
                if (textured ? normalized_total==0 : area==0) begin
                    slot_result[slot_in]<=textured ? 64'd0 : 64'h00000000fefefefe;
                    state[slot_in]<=DONE;
                end else if (textured) begin
                    slot_result[slot_in]<=channels[63:0];
                    state[slot_in]<=|varying_pairs ? FILL : DONE;
                end else begin
                    slot_result[slot_in]<=0;
                    state[slot_in]<=U_DRAW;
                end
            end
        end
    end
endmodule

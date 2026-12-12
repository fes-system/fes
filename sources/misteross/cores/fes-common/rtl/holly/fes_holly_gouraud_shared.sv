// A single owner runs either exact color domain. Two physical channels
// compute four passes of the textured reciprocal pipeline or two passes
// of the untextured stock radix recurrence. Their input/output captures
// are shared, but the original 24-/35-bit domains are kept distinct.
module fes_holly_gouraud_shared(
    input logic clk, reset, cancel, in_valid, tex, out_take,
    input logic [34:0] area,
    input logic [104:0] weights,
    input logic [167:0] channels,
    output logic in_ready, out_valid, out_zero,
    output logic [55:0] result
);
    typedef enum logic [1:0] {IDLE, FILL, U_DRAW, DONE} state_t;
    state_t state;
    logic [104:0] held_weights;
    logic [34:0] denominator;
    logic [2:0] issued;
    logic u_group;
    logic [2:0] u_bit;
    logic [1:0] tag0,tag1,tag2,tag3,tag4,tag5;
    logic v0,v1,v2,v3,v4,v5;
    logic [11:0] reciprocal;
    logic [1:0] normalization;
    logic [33:0] num [2];
    logic [67:0] scratch_q;
    // Dot groups use one 1R/1W synchronous scratch. Distinct in-flight
    // tags prevent a same-address read/write; no RDW mode is relied on.
    (* ram_style="block", ramstyle="M20K, no_rw_check" *) logic [67:0] scratch [4];
    wire [25:0] normalized_total =
        {2'b0,weights[23:0]} + {2'b0,weights[35+:24]} + {2'b0,weights[70+:24]};
    wire [1:0] normal_shift = normalized_total[25] ? 2'd0 : normalized_total[24] ? 2'd1 : 2'd2;
    wire [8:0] color_bin = 9'((normalized_total << normal_shift) >> 16);
    (* ram_style="block", ramstyle="M20K" *) logic [11:0] color_seeds [512];
    initial $readmemh("color-seeds.hex", color_seeds);
    // A draining result still belongs to the old token up to this edge.
    // The following divider launch may reuse the same owner without a bubble.
    assign in_ready = !reset && !cancel && (state == IDLE || (state == DONE && out_take));
    assign out_valid = !reset && !cancel && state == DONE;
    wire launch = in_valid && in_ready;
    wire issue = state==FILL && issued < 3'd4;
    wire table_write = v2 && !reset && !cancel;
    wire table_read = v4 && !reset && !cancel;
    always_ff @(posedge clk) begin
        if (launch && tex) begin
            reciprocal <= color_seeds[color_bin];
            normalization <= normal_shift;
        end
        if (table_write) scratch[tag2] <= {num[1],num[0]};
        if (table_read) scratch_q <= scratch[tag4];
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || cancel)
        table_write && table_read |-> tag2 != tag4);
    assert property (@(posedge clk) disable iff (reset || cancel)
        out_valid && !out_take |=> out_valid && $stable({out_zero,result}));
`endif
    logic [7:0] shade [2];
    logic [7:0] uresult [2];
    for (genvar l=0;l<2;l++) begin : lane
        wire [2:0] channel_id = {issued[1:0],1'(l)};
        wire [1:0] u_channel = {u_group,1'(l)};
        wire [2:0] u_bit_offset = 3'd7-u_bit;
        (* multstyle = "dsp" *) logic [31:0] history [3];
        logic [32:0] pair;
        logic [31:0] tail;
        wire [34:0] u_operand [3];
        for (genvar z=0;z<3;z++) begin : vertex
            wire [7:0] c = channel_id==7 ? 8'd0 : channels[z*56+8*channel_id+:8];
            wire [7:0] u_c = channels[z*56+8*u_channel+:8];
            assign u_operand[z] = u_c[u_bit_offset] ? held_weights[z*35+:35] : 35'd0;
            always_ff @(posedge clk) if (issue) history[z] <= c * held_weights[z*35+:24];
        end
        logic [25:0] estimate_product;
        logic [7:0] estimate, estimate_fix;
        wire [8:0] next_estimate = {1'b0,estimate} + 9'd1;
        (* multstyle = "dsp" *) logic [33:0] threshold;
        always_ff @(posedge clk) begin
            if (v0) begin pair <= {1'b0,history[0]} + {1'b0,history[1]}; tail <= history[2]; end
            if (v1) num[l] <= {1'b0,pair} + {2'b0,tail};
            if (v2) estimate_product <= num[l][33:20] * reciprocal;
            if (v3) begin
                case (normalization)
                    2'd0: estimate<=estimate_product[24:17];
                    2'd1: estimate<=estimate_product[23:16];
                    default: estimate<=estimate_product[22:15];
                endcase
            end
            if (v4) begin
                threshold <= next_estimate * denominator[25:0];
                estimate_fix <= estimate;
            end
        end
        assign shade[l] = estimate_fix + 8'(scratch_q[34*l+:34] >= threshold);
        logic [34:0] rem_q;
        logic [7:0] quotient;
        wire [36:0] subtotal = (u_bit==0 ? 37'b0 : {1'b0,rem_q,1'b0}) +
             {2'b0,u_operand[0]} + {2'b0,u_operand[1]} + {2'b0,u_operand[2]};
        wire [37:0] diff0 = {1'b0,subtotal} - {3'b0,denominator};
        wire [37:0] diff1 = {1'b0,subtotal} - {2'b0,denominator,1'b0};
        wire [1:0] digit = !diff1[37] ? 2'd2 : !diff0[37] ? 2'd1 : 2'd0;
        // Eight modular updates discard any prior channel's quotient bits.
        // Match stock even for over-area weights and a wrapped 37-bit sum.
        assign uresult[l] = {quotient[6:0],1'b0} + 8'(digit);
        always_ff @(posedge clk) if(state==U_DRAW) begin
            rem_q <= digit==2 ? diff1[34:0] : digit==1 ? diff0[34:0] : subtotal[34:0];
            quotient <= uresult[l];
        end
    end
    always_ff @(posedge clk) begin
        if (reset || cancel) begin
            state<=IDLE; v0<=0;v1<=0;v2<=0;v3<=0;v4<=0;v5<=0;
        end else begin
            {v5,v4,v3,v2,v1,v0}<={v4,v3,v2,v1,v0,issue};
            if (issue) begin issued<=issued+1'b1;tag0<=issued[1:0]; end
            if (v0) tag1<=tag0;
            if (v1) tag2<=tag1;
            if (v2) tag3<=tag2;
            if (v3) tag4<=tag3;
            if (v4) tag5<=tag4;
            if (launch) begin
                held_weights<=weights; issued<=0;u_group<=0;u_bit<=0;
                denominator<=tex ? {9'b0,normalized_total} : area;
                out_zero<=tex && normalized_total==0;
                // Texture's existing material/offset mux owns zero output.
                // Area=0 always takes the stock restoring digit 2. Eight 2s give 254 modulo 256.
                if (tex ? normalized_total==0 : area==0) begin
                    result<=tex ? 56'd0 : 56'h000000fefefefe;state<=DONE;
                end else begin result<=0;state<=tex ? FILL : U_DRAW; end
            end else case (state)
                FILL: if (v5) begin
                    case(tag5)
                        0:result[15:0]<={shade[1],shade[0]};
                        1:result[31:16]<={shade[1],shade[0]};
                        2:result[47:32]<={shade[1],shade[0]};
                        3:begin result[55:48]<=shade[0];state<=DONE; end
                    endcase
                end
                U_DRAW:begin
                    u_bit<=u_bit+1'b1;
                    if (&u_bit) begin
                        if (!u_group) begin result[15:0]<={uresult[1],uresult[0]};u_group<=1;end
                        else begin result[31:16]<={uresult[1],uresult[0]};state<=DONE;end
                    end
                end
                DONE: if(out_take) state<=IDLE;
                default: ;
            endcase
        end
    end
endmodule

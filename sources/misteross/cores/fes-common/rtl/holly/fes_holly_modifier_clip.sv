// Serial viewport clip for finite projected modifier XYZ (z = reciprocal W).
// One shared operand converter, shift-add multiplier and restoring divider.
module fes_holly_modifier_clip #(
    parameter int TILES_X=20, TILES_Y=15,
    parameter bit CAPTURE_INPUTS=1
) (
    input logic clk, reset, start,
    output logic ready,
    input logic [2:0][31:0] in_x, in_y, in_q,
    output logic out_valid,
    input logic out_ready,
    output logic out_last, done, unsupported,
    output logic [2:0][25:0] out_x, out_y,
    output logic [2:0][31:0] out_q,
    output logic [1:0] raw_coord, raw_vertex,
    input logic [31:0] shared_raw
);
    localparam int W=48;
    localparam int M=2*W;
    typedef logic signed [W-1:0] fixed_t;
    typedef struct packed {fixed_t x,y,q;} vertex_t;
    localparam fixed_t MAX_X=fixed_t'(TILES_X) <<< 19;
    localparam fixed_t MAX_Y=fixed_t'(TILES_Y) <<< 19;
    typedef enum logic [4:0] {IDLE, CONVERT, CONVERT_STORE, BEGIN_EDGE, EDGE_LAST, EDGE_PAIR,
        CROSS_DISTANCE, CROSS_DIVISOR, COORD_DELTA, COORD_ABS, MUL, DIV, ROUND_OFFSET, INTERPOLATE, PUSH_INTERSECTION, PUSH_ENDPOINT, NEXT_PAIR, VERIFY,
        FAN_ROOT, FAN_PREV, EMIT, FINISH} state_t;
    state_t state;
    // At most 7 vertices are possible after four half-plane clips, one more
    // slot is retained for defensive bounds. The alternating input/output
    // polygons occupy two halves of one synchronous, single-port scratch RAM.
    (* ramstyle = "M20K, no_rw_check" *) vertex_t vertices [16];
    logic ram_read, ram_write;
    logic [3:0] ram_address;
    vertex_t ram_data, ram_q, prev_vertex, intersection;
    logic input_bank;
    logic [3:0] input_count, output_count;
    logic [2:0] pair_index, verify_index, fan_index;
    logic [1:0] edge_index, coord_index, vertex_index;
    logic interp_q, endpoint_inside, bad;

    assign ready = state == IDLE && !reset;
    assign done = state == FINISH && !reset;
    assign unsupported = done && bad;
    assign out_valid = state == EMIT && !reset;
    assign out_last = out_valid && {1'b0,fan_index}+4'd2 == input_count;

    typedef struct packed {logic [25:0] x,y; logic [31:0] q;} raster_vertex_t;
    // Final fan is reached only after all four clipping passes and
    // vertex verification complete. It reuses the departed edge's
    // previous vertex and crossing/conversion registers.
    wire raster_vertex_t fan_root = {prev_vertex.x[25:0],prev_vertex.y[25:0],prev_vertex.q[31:0]};
    wire raster_vertex_t fan_prev = {intersection.x[25:0],intersection.y[25:0],intersection.q[31:0]};
    wire raster_vertex_t narrow_read = {ram_q.x[25:0],ram_q.y[25:0],ram_q.q[31:0]};
    assign out_x = {narrow_read.x,fan_prev.x,fan_root.x};
    assign out_y = {narrow_read.y,fan_prev.y,fan_root.y};
    assign out_q = {narrow_read.q,fan_prev.q,fan_root.q};

    logic [31:0] raw;
    assign raw_coord = coord_index;
    assign raw_vertex = vertex_index;
    if (CAPTURE_INPUTS) begin : sampled_request
        logic [2:0][31:0] raw_x, raw_y, raw_q;
        always_ff @(posedge clk) if (!reset && state==IDLE && start) begin
            raw_x<=in_x;
            raw_y<=in_y;
            raw_q<=in_q;
        end
        assign raw = coord_index == 0 ? raw_x[vertex_index] :
                     coord_index == 1 ? raw_y[vertex_index] : raw_q[vertex_index];
    end else begin : caller_held_request
        // The memo owns this bundle until done, including output stalls.
        // Its key-compare RAM is never active during child conversions.
        assign raw = shared_raw;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            state!=IDLE |-> $stable({in_x,in_y,in_q}));
`endif
    end
    wire [7:0] exponent = raw[30:23];
    wire raw_depth = coord_index==2;
    // Add the high-limb distance to the exponent bias before subtraction.
    // Upper offsets below 24 have wrapped by 64 and expose only zeroes.
    wire [23:0] significand = {1'b1,raw[22:0]};
    wire underflow = exponent < (raw_depth ? 8'd102 : 8'd112);
    wire high_limb = state == CONVERT_STORE;
    wire [5:0] bias = raw_depth ? (high_limb ? 6'd47 : 6'd23) :
                                  (high_limb ? 6'd57 : 6'd33);
    wire [5:0] fp_shift = bias - exponent[5:0];
    wire outside_window = underflow || (high_limb && fp_shift < 6'd24);
    wire [24:0] fp_window = outside_window ? 25'd0 : 25'({significand,26'b0} >> fp_shift);
    // At largest exponent the only representable input is exact -2**47.
    wire [7:0] largest_exponent = raw_depth ? 8'd150 : 8'd160;
    wire raw_ok = exponent < largest_exponent ||
                  (exponent==largest_exponent && raw[31] && raw[22:0]==0);

    wire vertex_t next_vertex = ram_q;
    wire clip_y = edge_index[1];
    wire fixed_t limit = !edge_index[0] ? '0 : clip_y ? MAX_Y : MAX_X;
    wire fixed_t prev_axis = clip_y ? prev_vertex.y : prev_vertex.x;
    wire fixed_t next_axis = clip_y ? next_vertex.y : next_vertex.x;
    wire next_inside = edge_index[0] ? next_axis<=limit : next_axis>=limit;
    wire next_at_limit = next_axis == limit;
    // The RAM read belongs to the previous endpoint on EDGE_LAST and on
    // nonterminal NEXT_PAIR. Capture the classification on that edge and
    // use the same comparator for the new endpoint on EDGE_PAIR.
    logic prev_inside, prev_at_limit;
    wire crossing = (prev_inside != next_inside) && !prev_at_limit && !next_at_limit;
    // Strict crossing: exactly one endpoint is below the boundary.
    wire prev_less = edge_index[0] ? prev_inside : !prev_inside;
    wire fixed_t from_value = interp_q ? prev_vertex.q : clip_y ? prev_vertex.x : prev_vertex.y;
    wire fixed_t to_value = interp_q ? next_vertex.q : clip_y ? next_vertex.x : next_vertex.y;
    wire vertex_t checked = ram_q;
    wire result_ok = checked.x >= 0 && checked.y >= 0 && checked.x <= MAX_X && checked.y <= MAX_Y &&
                     checked.x[W-1:25]=='0 && checked.y[W-1:25]=='0 && checked.q[W-1:32]=='0;
    logic [W-1:0] clip_operand;
    // Shift-add multiplication: only the high half has an adder. The
    // accumulator and multiplier share one 96-bit register with division.
    // In division the high half holds the partial remainder. The low half
    // shifts out the remaining numerator and shifts in one quotient bit.
    logic [M-1:0] work;
    logic [6:0] remaining;
    // One 25-bit lane reused for the low 24 and upper 25 result bits.
    // Normal operations commit only on the high-limb microphase.
    localparam int L=24;
    logic high_phase, low_carry;
    logic [L-1:0] low_result;
    logic [L:0] lane_a,lane_b;
    logic alu_sub,alu_cin;
    wire divided_alu_phase = state inside {CROSS_DISTANCE,CROSS_DIVISOR,
        COORD_DELTA,COORD_ABS,MUL,DIV,ROUND_OFFSET,INTERPOLATE};
    // Keep the original two raw-input clocks. CONVERT uses the freshly
    // aligned low magnitude, CONVERT_STORE uses registered high magnitude.
    // The raw word (including its sign) does not prefetch until STORE.
    wire lane_high = high_phase || state==CONVERT_STORE;
    function automatic logic [L:0] limb(input logic [W:0] value);
        return lane_high ? value[W:L] : {1'b0,value[L-1:0]};
    endfunction
    // Compare high limbs while the ALU subtracts the low limbs.
    // On a tie the low subtraction borrows exactly when to < from.
    logic delta_less, delta_equal;
    always_ff @(posedge clk) if (state==COORD_DELTA && !high_phase) begin
        delta_less <= $signed(to_value[W-1:L]) < $signed(from_value[W-1:L]);
        delta_equal <= to_value[W-1:L] == from_value[W-1:L];
    end
    wire delta_negative = delta_less || (delta_equal && !low_carry);
    logic coord_negative,round_latched;
    wire [W:0] rem_shifted = {work[M-1:W],work[W-1]};
    always_comb begin
        lane_a='0; lane_b='0;
        alu_sub=0; alu_cin=0;
        case(state)
            CONVERT, CONVERT_STORE: begin
                lane_b = {1'b0,fp_window[24:1]};
                alu_sub = raw[31];
                alu_cin = state==CONVERT && (raw[31] ^ fp_window[0]);
            end
            CROSS_DISTANCE: begin
                lane_a=limb({1'b0,prev_less ? limit : prev_axis});
                lane_b=limb({1'b0,prev_less ? prev_axis : limit});
                alu_sub=1;alu_cin=1;
            end
            CROSS_DIVISOR: begin
                lane_a=limb({1'b0,prev_less ? next_axis : prev_axis});
                lane_b=limb({1'b0,prev_less ? prev_axis : next_axis});
                alu_sub=1;alu_cin=1;
            end
            COORD_DELTA: begin
                lane_a=limb({to_value[W-1],to_value});
                lane_b=limb({from_value[W-1],from_value});
                alu_sub=1;alu_cin=1;
            end
            COORD_ABS: begin
                lane_b=limb({1'b0,work[W-1:0]});
                alu_sub=1;alu_cin=1;
            end
            MUL: begin
                lane_a=limb({1'b0,work[M-1:W]});
            end
            DIV, ROUND_OFFSET: begin
                lane_a=limb({rem_shifted[W:1],state==DIV && rem_shifted[0]});
                alu_sub=1;alu_cin=1;
            end
            INTERPOLATE: begin
                lane_a=limb({from_value[W-1],from_value});
                lane_b=limb({1'b0,work[W-1:0]});
                alu_sub=coord_negative; alu_cin=coord_negative ^ round_latched;
            end
            default: ;
        endcase
        if (state inside {DIV,ROUND_OFFSET} || (state==MUL && work[0]))
            lane_b=limb({1'b0,clip_operand});
    end
    // The low limb's top bit is its carry-out, not an operand bit.
    // In particular do not complement that zero bit for a subtraction.
    wire [L:0] selected_b = lane_b ^ {lane_high && alu_sub,{L{alu_sub}}};
    wire [L+1:0] carry_sum = {lane_a,1'b1} +
                            {selected_b,lane_high ? low_carry : alu_cin};
    wire unused_carry_lsb = &{1'b0,carry_sum[0]};
    wire [L:0] lane_result = carry_sum[L+1:1];
    wire [W:0] alu = {lane_result,low_result};
    // The two magnitudes are immutable through the current crossing's
    // coordinate pair. MUL reads distance, DIV/ROUND read divisor. Each
    // phase has an older commit edge available to prime this single port.
    // Keep this 96-bit scratchpair in registers/logic instead of 2 M20Ks (0.2% util).
    logic [W-1:0] clip_operands [2];
    wire write_clip_operand = !reset && high_phase && state inside {CROSS_DISTANCE,CROSS_DIVISOR};
    wire read_clip_distance = !reset && high_phase && state inside {COORD_DELTA,COORD_ABS};
    wire read_clip_divisor = !reset && high_phase && state==MUL && remaining==1;
    wire clip_operand_address = write_clip_operand ? state==CROSS_DIVISOR : read_clip_divisor;
    always_ff @(posedge clk) begin
        if (write_clip_operand) clip_operands[clip_operand_address] <= alu[W-1:0];
        else if (read_clip_distance || read_clip_divisor) clip_operand <= clip_operands[clip_operand_address];
    end
`ifdef VERILATOR
    logic [W-1:0] distance, divisor;
    always_ff @(posedge clk) if (write_clip_operand) begin
        if (state==CROSS_DIVISOR) divisor<=alu[W-1:0]; else distance<=alu[W-1:0];
    end
    assert property (@(posedge clk) disable iff(reset) state==MUL |-> clip_operand==distance);
    assert property (@(posedge clk) disable iff(reset) state inside {DIV,ROUND_OFFSET} |-> clip_operand==divisor);
    assert property (@(posedge clk) !(write_clip_operand && (read_clip_distance || read_clip_divisor)));
`endif
    always_ff @(posedge clk) begin
        if (reset) high_phase<=0;
        else begin
            high_phase<=divided_alu_phase && !high_phase;
            if (state==CONVERT || (divided_alu_phase && !high_phase))
                {low_carry,low_result}<=lane_result;
        end
    end
    wire [M-1:0] mul_step = {alu,work[W-1:1]};
    wire quotient_bit = !alu[W];
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state==COORD_DELTA && high_phase |-> delta_negative==alu[W]);
`endif
    // Ties use even parity of the final coordinate, not of its delta.
    wire round_up = !alu[W] && ((|alu[W-1:0]) || (from_value[0] ^ work[0]));

    wire last_pair = {1'b0,pair_index}+4'd1 == input_count;
    wire last_check = {1'b0,verify_index}+4'd1 == input_count;
    always_comb begin
        ram_read = 0;
        ram_write = 0;
        ram_address = 0;
        ram_data = '0;
        case (state)
            CONVERT_STORE: if (coord_index==2) begin
                ram_write = 1;
                ram_address = {2'b0,vertex_index};
                ram_data = {intersection.x,intersection.y,alu[W-1:0]};
            end
            BEGIN_EDGE: begin
                ram_read = 1;
                ram_address = {input_bank,3'(input_count-1'b1)};
            end
            EDGE_LAST: begin
                ram_read = 1;
                ram_address = {input_bank,3'd0};
            end
            PUSH_INTERSECTION, PUSH_ENDPOINT: if (output_count<7) begin
                ram_write = 1;
                ram_address = {!input_bank,output_count[2:0]};
                ram_data = state==PUSH_INTERSECTION ? intersection : next_vertex;
            end
            NEXT_PAIR: if (!last_pair) begin
                ram_read = 1;
                ram_address = {input_bank,pair_index+3'd1};
            end else if (output_count>=3 && edge_index==3) begin
                ram_read = 1;
                ram_address = {!input_bank,3'd0};
            end
            VERIFY: if (result_ok) begin
                ram_read = 1;
                ram_address = {input_bank,last_check ? 3'd0 : verify_index+3'd1};
            end
            FAN_ROOT, FAN_PREV: begin
                ram_read = 1;
                ram_address = {input_bank,state==FAN_ROOT ? 3'd1 : 3'd2};
            end
            EMIT: if (out_ready && !out_last) begin
                ram_read = 1;
                ram_address = {input_bank,fan_index+3'd2};
            end
            default: ;
        endcase
    end
    // Previous endpoint, current endpoint and the raster fan root are
    // all stored vertices already. The write port is idle on the three
    // edges that acquire the previous endpoint or root, so reuse its
    // registered memory output instead of copying the wide read bus.
    wire prev_side_capture = !reset && (state==EDGE_LAST ||
                                        (state==NEXT_PAIR && !last_pair));
    wire prev_read = prev_side_capture || (!reset && state==FAN_ROOT);
    always_ff @(posedge clk) if (prev_side_capture) begin
        prev_inside <= next_inside;
        prev_at_limit <= next_at_limit;
    end
    wire [2:0] prev_slot = state==EDGE_LAST ? 3'(input_count-1'b1) :
                           state==FAN_ROOT ? 3'd0 : pair_index;
    // Independent one-read bank; each committed vertex is written to both
    // RAMs on the same edge. An output-register read replaces the soft
    // previous-vertex latch without adding an edge to the request.
    (* ramstyle = "M20K, no_rw_check" *) vertex_t prior_vertices [16];
    always_ff @(posedge clk) begin
        if (ram_write) begin
            vertices[ram_address] <= ram_data;
            prior_vertices[ram_address] <= ram_data;
        end
        if (prev_read) prev_vertex <= prior_vertices[{input_bank,prev_slot}];
        if (ram_read) ram_q <= vertices[ram_address];
    end
`ifdef VERILATOR
    assert property (@(posedge clk) !(ram_read && ram_write));
    assert property (@(posedge clk) !(prev_read && ram_write));
    assert property (@(posedge clk) disable iff(reset) prev_read |=> prev_vertex==$past(ram_q));
    assert property (@(posedge clk) disable iff(reset)
        state inside {EDGE_PAIR,CROSS_DISTANCE,CROSS_DIVISOR} |->
        prev_inside == (edge_index[0] ? prev_axis<=limit : prev_axis>=limit) &&
        prev_at_limit == (prev_axis==limit));
`endif

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            bad <= 0;
        end else if (!divided_alu_phase || high_phase) case (state)
            IDLE: if(start) begin
                input_bank<=0; vertex_index<=0; coord_index<=0; input_count<=3;
                edge_index<=0; bad<=0; state<=CONVERT;
            end
            CONVERT: begin
                if(!raw_ok) begin bad<=1; state<=FINISH; end
                else state<=CONVERT_STORE;
            end
            CONVERT_STORE: begin
                state<=CONVERT;
                case (coord_index)
                    0: begin intersection.x<=alu[W-1:0]; coord_index<=1; end
                    1: begin intersection.y<=alu[W-1:0]; coord_index<=2; end
                    default: begin
                        coord_index<=0;
                        if(vertex_index==2) state<=BEGIN_EDGE;
                        else vertex_index<=vertex_index+1'b1;
                    end
                endcase
            end
            BEGIN_EDGE: begin pair_index<=0; output_count<=0; state<=EDGE_LAST; end
            EDGE_LAST: state<=EDGE_PAIR;
            EDGE_PAIR: begin
                endpoint_inside<=next_inside;
                if(crossing) begin
                    interp_q<=0;
                    if(clip_y) intersection.y<=limit;
                    else intersection.x<=limit;
                    state<=CROSS_DISTANCE;
                end else state<=next_inside ? PUSH_ENDPOINT : NEXT_PAIR;
            end
            CROSS_DISTANCE: state<=CROSS_DIVISOR;
            CROSS_DIVISOR: state<=COORD_DELTA;
            COORD_DELTA: begin
                coord_negative<=delta_negative;
                work<={{W{1'b0}},alu[W-1:0]};
                remaining<=7'(W);
                state<=delta_negative ? COORD_ABS : MUL;
            end
            COORD_ABS: begin work<={{W{1'b0}},alu[W-1:0]};state<=MUL;end
            MUL: begin
                work<=mul_step;
                remaining<=remaining-1'b1;
                if(remaining==1) begin
                    // A strict boundary crossing has distance < divisor.
                    // Therefore product=abs(delta)*distance < 2**W*divisor:
                    // its high W-bit half is already a legal remainder.
                    // The skipped quotient prefix is exactly zero.
                    remaining<=7'(W);
                    state<=DIV;
                end
            end
            DIV: begin
                work<={quotient_bit ? alu[W-1:0] : rem_shifted[W-1:0],
                       work[W-2:0],quotient_bit};
                remaining<=remaining-1'b1;
                if(remaining==1) state<=ROUND_OFFSET;
            end
            ROUND_OFFSET: begin round_latched<=round_up; state<=INTERPOLATE; end
            INTERPOLATE: begin
                // Strict 0<distance/divisor<1 guarantees that the rounded
                // final fixed value lies between the two input endpoints.
                if(!interp_q) begin
                    if(clip_y) intersection.x<=alu[W-1:0];
                    else intersection.y<=alu[W-1:0];
                    interp_q<=1;
                    state<=COORD_DELTA;
                end else begin
                    intersection.q<=alu[W-1:0];
                    state<=PUSH_INTERSECTION;
                end
            end
            PUSH_INTERSECTION: begin
                if(output_count>=7) begin bad<=1;state<=FINISH;end
                else begin
                    output_count<=output_count+1'b1;
                    state<=endpoint_inside ? PUSH_ENDPOINT : NEXT_PAIR;
                end
            end
            PUSH_ENDPOINT: begin
                if(output_count>=7) begin bad<=1;state<=FINISH;end
                else begin
                    output_count<=output_count+1'b1;
                    state<=NEXT_PAIR;
                end
            end
            NEXT_PAIR: if(!last_pair) begin
                pair_index<=pair_index+1'b1;
                state<=EDGE_PAIR;
            end else if(output_count<3) state<=FINISH;
            else begin
                input_bank<=!input_bank;
                input_count<=output_count;
                edge_index<=edge_index+1'b1;
                verify_index<=0;
                state<=edge_index==3 ? VERIFY : BEGIN_EDGE;
            end
            VERIFY: begin
                if(!result_ok) begin bad<=1;state<=FINISH;end
                else if(last_check) begin fan_index<=1;state<=FAN_ROOT;end
                else verify_index<=verify_index+1'b1;
            end
            FAN_ROOT: state<=FAN_PREV;
            FAN_PREV: begin intersection<=ram_q; state<=EMIT; end
            EMIT: if(out_ready) begin
                if(out_last) state<=FINISH;
                else begin intersection<=ram_q; fan_index<=fan_index+1'b1; end
            end
            FINISH: state<=IDLE;
            default: state<=IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state == INTERPOLATE && high_phase |-> work[M-1:W]<divisor && alu[W]==alu[W-1]);
    assert property (@(posedge clk) disable iff (reset)
        state == MUL && high_phase && remaining == 1 |-> distance < divisor &&
                                               mul_step[M-1:W] < divisor);
`endif
endmodule

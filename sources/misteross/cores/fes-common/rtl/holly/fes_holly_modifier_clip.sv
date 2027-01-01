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
    localparam int L=W/2;
    typedef logic signed [W-1:0] fixed_t;
    typedef struct packed {fixed_t x,y,q;} vertex_t;
    localparam fixed_t MAX_X=fixed_t'(TILES_X) <<< 19;
    localparam fixed_t MAX_Y=fixed_t'(TILES_Y) <<< 19;
    typedef enum logic [4:0] {IDLE, CONVERT, CONVERT_STORE, BEGIN_EDGE, EDGE_LAST, EDGE_PAIR,
        CROSS_DISTANCE, CROSS_DIVISOR, COORD_DELTA, COORD_ABS, MUL, DIV, ROUND_OFFSET, INTERPOLATE, PUSH_INTERSECTION, PUSH_ENDPOINT, NEXT_PAIR, VERIFY,
        FAN_ROOT, FAN_PREV, EMIT, FINISH} state_t;
    state_t state;
    // A surviving endpoint keeps the same vertex payload. Alternate
    // the logical polygon banks as before, but copy its five-bit slot.
    // The four clips have independent ranges of seven intersection
    // addresses. Use the eighth slot of three ranges for X/Y/Q input.
    // Three 40-bit payload banks and one 24-bit tail use the same
    // four physical blocks as the packed 144-bit array. Only hold
    // the two eight-bit tails until committing the third component.
    (* ramstyle = "M20K, no_rw_check" *) logic [39:0] vx[32],vy[32],vq[32];
    (* ramstyle = "M20K, no_rw_check" *) logic [23:0] tails[32];
    logic [7:0] high_x,high_y;
    (* ramstyle = "MLAB, no_rw_check" *) logic [4:0] slots [16];
    logic ram_read, ram_write;
    logic [3:0] ram_address;
    vertex_t ram_q, prev_vertex;
`ifdef VERILATOR
    vertex_t ram_data;
    typedef struct packed {fixed_t x,y;} scratch_t;
    scratch_t intersection;
`endif
    logic input_bank;
    logic [3:0] input_count, output_count;
    logic [2:0] pair_index, verify_index, fan_index;
    logic [1:0] edge_index, coord_index, vertex_index;
    logic interp_q, endpoint_inside, bad;

    assign ready = state == IDLE && !reset;
    assign done = state == FINISH && !reset;
    assign unsupported = done && bad;
    assign out_valid = state == EMIT && !reset;
    wire last_fan = {1'b0,fan_index}+4'd2 == input_count;
    assign out_last = out_valid && last_fan;

    typedef struct packed {logic [25:0] x,y; logic [31:0] q;} raster_vertex_t;
    // Final fan is reached only after all four clipping passes and
    // vertex verification complete. Its root reuses the departed
    // edge's previous vertex, with a narrow previous fan sample.
    wire raster_vertex_t fan_root = {prev_vertex.x[25:0],prev_vertex.y[25:0],prev_vertex.q[31:0]};
    raster_vertex_t fan_prev;
    wire raster_vertex_t narrow_read = {ram_q.x[25:0],ram_q.y[25:0],ram_q.q[31:0]};
    always_ff @(posedge clk) if (state==FAN_PREV || (state==EMIT && out_ready && !out_last))
        fan_prev <= narrow_read;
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
    // CONVERT ends at the product register, so neither the raw word nor the
    // multiplier shares a clock with the ALU. The scale is plus or minus a
    // power of two, which gives an exact two's complement product without a
    // separate negation. An underflow scales by zero.
    wire [23:0] significand = {1'b1,raw[22:0]};
    wire underflow = exponent < (raw_depth ? 8'd102 : 8'd112);
    // The exponent above the underflow limit is 0..48. From 24 up, the
    // product is the 48-bit result. Below that it is held 24 places higher.
    wire [5:0] fp_place = exponent[5:0] - (raw_depth ? 6'd38 : 6'd48);
    wire fp_small = fp_place[5:3] < 3;
    wire [1:0] fp_byte = fp_small ? fp_place[4:3] : 2'(fp_place[5:3]-3'd3);
    // One bit set for a positive scale. A negative one sets every bit above it too.
    logic [7:0] fp_bits;
    logic [3:0] fp_here,fp_above;
    logic signed [25:0] fp_scale;
    always_comb begin
        for (int i=0;i<8;i++)
            fp_bits[i] = raw[31] ? 3'(i)>=fp_place[2:0] : 3'(i)==fp_place[2:0];
        for (int i=0;i<4;i++) begin
            fp_here[i] = !underflow && fp_byte==2'(i);
            fp_above[i] = !underflow && raw[31] && fp_byte<2'(i);
        end
        for (int i=0;i<3;i++)
            fp_scale[8*i+:8] = {8{fp_above[i]}} | ({8{fp_here[i]}} & fp_bits);
        fp_scale[25:24] = {raw[31] && !underflow,fp_above[3] || (fp_here[3] && fp_bits[0])};
    end
    (* multstyle = "dsp" *) logic signed [W-1:0] fp_term;
    logic fp_fraction;
    always_ff @(posedge clk) begin
        fp_term <= W'($signed({1'b0,significand}) * fp_scale);
        fp_fraction <= fp_small;
    end
    // Round halves away from zero. A negative value is already rounded
    // down, so it only rounds up when it is strictly above the half.
    wire fp_round = fp_fraction && fp_term[L-1] && (!fp_term[W-1] || |fp_term[L-2:0]);
    // At largest exponent the only representable input is exact -2**47.
    wire [7:0] largest_exponent = raw_depth ? 8'd150 : 8'd160;
    wire raw_ok = exponent < largest_exponent ||
                  (exponent==largest_exponent && raw[31] && raw[22:0]==0);

    wire vertex_t next_vertex = ram_q;
    wire clip_y = edge_index[1];
    wire fixed_t limit = !edge_index[0] ? '0 : clip_y ? MAX_Y : MAX_X;
    // Axis comparison and interpolation never issue together.
    // In the crossing phases select the clipped coordinate. During
    // interpolation select the other axis, then the reciprocal depth.
    wire boundary_phase = state inside {EDGE_LAST,NEXT_PAIR,EDGE_PAIR,CROSS_DISTANCE,CROSS_DIVISOR};
    wire coordinate_y = boundary_phase ? clip_y : !clip_y;
    wire coordinate_q = !boundary_phase && interp_q;
    wire fixed_t from_value = coordinate_q ? prev_vertex.q : coordinate_y ? prev_vertex.y : prev_vertex.x;
    wire fixed_t to_value = coordinate_q ? next_vertex.q : coordinate_y ? next_vertex.y : next_vertex.x;
`ifdef VERILATOR
    wire fixed_t prev_axis = from_value;
`endif
    wire fixed_t next_axis = to_value;
    wire next_inside = edge_index[0] ? next_axis<=limit : next_axis>=limit;
    wire next_at_limit = next_axis == limit;
    // The RAM read belongs to the previous endpoint on EDGE_LAST and on
    // nonterminal NEXT_PAIR. Capture the classification on that edge and
    // use the same comparator for the new endpoint on EDGE_PAIR.
    logic prev_inside, prev_at_limit;
    wire crossing = (prev_inside != next_inside) && !prev_at_limit && !next_at_limit;
    // Strict crossing: exactly one endpoint is below the boundary.
    wire prev_less = edge_index[0] ? prev_inside : !prev_inside;
    wire vertex_t checked = ram_q;
    wire result_ok = checked.x >= 0 && checked.y >= 0 && checked.x <= MAX_X && checked.y <= MAX_Y &&
                     checked.x[W-1:25]=='0 && checked.y[W-1:25]=='0 && checked.q[W-1:32]=='0;
    // Shift-add multiplication: only the high half has an adder. The
    // accumulator and multiplier share one 96-bit register with division.
    // In division the high half holds the partial remainder. The low half
    // shifts out the remaining numerator and shifts in one quotient bit.
    logic [M-1:0] work;
    logic [6:0] remaining;
    // One 25-bit lane reused for the low 24 and upper 25 result bits.
    // Normal operations commit only on the high-limb microphase.
    logic high_phase, low_carry;
    logic [L-1:0] low_result,clip_limb;
    logic [L:0] lane_a,lane_b;
    logic alu_sub,alu_cin;
    wire divided_alu_phase = state inside {CROSS_DISTANCE,CROSS_DIVISOR,
        COORD_DELTA,COORD_ABS,MUL,DIV,ROUND_OFFSET,INTERPOLATE};
    // CONVERT_STORE passes the top product limb through here. It is the high
    // limb of a large value, or the low limb of a small one, which it rounds.
    // The rounding never carries out: a small value has a magnitude of at
    // least one half, so a negative one never rounds up to zero.
    function automatic logic [L:0] limb(input logic [W:0] value);
        return high_phase ? value[W:L] : {1'b0,value[L-1:0]};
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
    wire [L:0] first_limb = limb({!boundary_phase && from_value[W-1],from_value});
    wire [L:0] second_limb = state==CROSS_DISTANCE ? limb({1'b0,limit}) :
        limb({!boundary_phase && to_value[W-1],to_value});
    wire reverse_subtract = boundary_phase && !prev_less;
    always_comb begin
        lane_a='0; lane_b='0;
        alu_sub=0; alu_cin=0;
        case(state)
            // The read before each pair has an idle low-limb ALU.
            // Prime the boundary there and finish its high limb on
            // the classification beat, even when no crossing follows.
            EDGE_LAST,NEXT_PAIR: lane_a={1'b0,limit[L-1:0]};
            EDGE_PAIR: lane_a={1'b0,limit[W-1:L]};
            CONVERT_STORE: begin
                lane_b = {1'b0,fp_term[W-1:L]};
                alu_cin = fp_round;
            end
            CROSS_DISTANCE,CROSS_DIVISOR,COORD_DELTA: begin
                lane_a=reverse_subtract ? first_limb : second_limb;
                lane_b=reverse_subtract ? second_limb : first_limb;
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
                // Ties use even parity of the final coordinate. Borrow
                // one more when a tie must round down, so the high
                // sign bit alone tells whether rounding is necessary.
                alu_sub=1;
                alu_cin=state==DIV || (from_value[0] ^ work[0]);
            end
            INTERPOLATE: begin
                lane_a=first_limb;
                lane_b=limb({1'b0,work[W-1:0]});
                alu_sub=coord_negative; alu_cin=coord_negative ^ round_latched;
            end
            default: ;
        endcase
        if (state inside {DIV,ROUND_OFFSET} || (state==MUL && work[0]))
            lane_b={1'b0,clip_limb};
    end
    // The low limb's top bit is its carry-out, not an operand bit.
    // In particular do not complement that zero bit for a subtraction.
    wire [L:0] selected_b = lane_b ^ {high_phase && alu_sub,{L{alu_sub}}};
    wire [L+1:0] carry_sum = {lane_a,1'b1} +
                            {selected_b,high_phase ? low_carry : alu_cin};
    wire unused_carry_lsb = &{1'b0,carry_sum[0]};
    wire [L:0] lane_result = carry_sum[L+1:1];
    wire [W:0] alu = {lane_result,low_result};
    wire converting = state==CONVERT_STORE;
    wire [W-1:0] store_value = {
        converting && fp_fraction ? {L{fp_term[W-1]}} : lane_result[L-1:0],
        !converting ? low_result : fp_fraction ? lane_result[L-1:0] : fp_term[L-1:0]};
    // Store both magnitudes in ALU order, one limb at a time.
    // The last delta or absolute-value phase primes distance. The
    // last multiply phase primes divisor. Each consuming low phase
    // fetches the high limb. A high phase requests low for the next pair.
    (* ramstyle = "M20K, no_rw_check" *) logic [L-1:0] clip_limbs [4];
    wire write_clip = !reset && state inside {CROSS_DISTANCE,CROSS_DIVISOR};
    wire read_clip = !reset && ((high_phase && state inside {COORD_DELTA,COORD_ABS}) ||
        state inside {MUL,DIV} || (state==ROUND_OFFSET && !high_phase));
    wire divisor_next = state inside {DIV,ROUND_OFFSET} ||
                        (state==MUL && remaining==1 && high_phase);
    wire [1:0] limb_address = write_clip ? {state==CROSS_DIVISOR,high_phase} :
                                          {divisor_next,!high_phase};
    always_ff @(posedge clk) begin
        if (write_clip) clip_limbs[limb_address] <= lane_result[L-1:0];
        else if (read_clip) clip_limb <= clip_limbs[limb_address];
    end
`ifdef VERILATOR
    logic [W-1:0] distance, divisor;
    always_ff @(posedge clk) if (write_clip && high_phase) begin
        if (state==CROSS_DIVISOR) divisor<=alu[W-1:0]; else distance<=alu[W-1:0];
    end
    assert property (@(posedge clk) disable iff(reset) state==MUL |-> {1'b0,clip_limb}==limb({1'b0,distance}));
    assert property (@(posedge clk) disable iff(reset) state inside {DIV,ROUND_OFFSET} |-> {1'b0,clip_limb}==limb({1'b0,divisor}));
    assert property (@(posedge clk) !(write_clip && read_clip));
`endif
    always_ff @(posedge clk) begin
        if (reset) high_phase<=0;
        else begin
            high_phase<=divided_alu_phase && !high_phase;
            if (state inside {EDGE_LAST,NEXT_PAIR} || (divided_alu_phase && !high_phase))
                {low_carry,low_result}<=lane_result;
        end
    end
    wire [M-1:0] mul_step = {alu,work[W-1:1]};
    wire quotient_bit = !alu[W];
    // The full delta, product and quotient states are disjoint.
    // Use one commit path for both directions of the scratch shift.
    wire delta_enable = state inside {COORD_DELTA, COORD_ABS};
    wire [M-1:0] div_step = {
        quotient_bit ? alu[W-1:0] : rem_shifted[W-1:0],
        work[W-2:0],quotient_bit};
    always_ff @(posedge clk) begin
        if (!reset && high_phase && (delta_enable || state inside {MUL,DIV}))
            work <= (state==DIV) ? div_step :
                    (state==MUL) ? mul_step : {{W{1'b0}},alu[W-1:0]};
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state==COORD_DELTA && high_phase |-> delta_negative==alu[W]);
`endif
    wire round_up = !alu[W];

    wire last_pair = {1'b0,pair_index}+4'd1 == input_count;
    wire last_check = {1'b0,verify_index}+4'd1 == input_count;
    always_comb begin
        ram_read = 0;
        ram_write = 0;
        ram_address = 0;
`ifdef VERILATOR
        ram_data = {intersection.x,intersection.y,store_value};
`endif
        case (state)
            CONVERT_STORE: if (coord_index==2) begin
                ram_write = 1;
                ram_address = {2'b0,vertex_index};
            end
            BEGIN_EDGE: begin
                ram_read = 1;
                ram_address = {input_bank,3'(input_count-1'b1)};
            end
            EDGE_LAST: begin
                ram_read = 1;
                ram_address = {input_bank,3'd0};
            end
            // The final interpolation limb already holds the whole
            // intersection. Commit the private scratch before advancing
            // its count. A canceled operation cannot publish this bank.
            INTERPOLATE: if (high_phase && interp_q && output_count<7) begin
                ram_write = 1;
                ram_address = {!input_bank,output_count[2:0]};
            end
            PUSH_ENDPOINT: if (output_count<7) begin
                ram_write = 1;
                ram_address = {!input_bank,output_count[2:0]};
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
            // Cancellation masks out_last even on the last triangle.
            // Avoid an invalid slot lookup on that disabled cycle too.
            EMIT: if (out_ready && !last_fan) begin
                ram_read = 1;
                ram_address = {input_bank,fan_index+3'd2};
            end
            default: ;
        endcase
    end
    // EDGE_LAST, NEXT_PAIR and FAN_ROOT advance the stream. The
    // vertex at the old read port is the next previous endpoint or
    // the root. Hold it before the synchronous read advances.
    wire prev_side_capture = !reset && (state==EDGE_LAST ||
                                        (state==NEXT_PAIR && !last_pair));
    wire prev_read = prev_side_capture || (!reset && state==FAN_ROOT);
    always_ff @(posedge clk) if (prev_side_capture) begin
        prev_inside <= next_inside;
        prev_at_limit <= next_at_limit;
    end
    wire retained = state==PUSH_ENDPOINT;
    // Every pass starts at the last slot and then reads 0,1,... .
    // Verification and final fan emission each restart at 0. Keep
    // both boundaries at write time and prime the following index
    // at each active read. Writes of the other polygon never consume
    // or advance the input's sequential read.
    logic [4:0] first_slot,last_slot,following_slot;
    wire [4:0] source_slot = state==BEGIN_EDGE ? last_slot :
                             ram_address[2:0]==0 ? first_slot : following_slot;
    wire [3:0] following_index = {ram_address[3],ram_address[2:0]+3'd1};
    wire [4:0] fresh_slot = state==CONVERT_STORE ? {vertex_index,3'd7} :
                                                  {edge_index,output_count[2:0]};
    // Build X, Y, Q in the unpublished physical slot. The final
    // component alone publishes the key. A cancel discards the
    // unfinished slot, and a rejected eighth endpoint writes nothing.
    wire write_bound = state==EDGE_PAIR && crossing && output_count<7;
    wire write_other = state==INTERPOLATE && high_phase && !interp_q && output_count<7;
    wire write_x = (state==CONVERT_STORE && coord_index==0) ||
                   (write_bound && !clip_y) || (write_other && clip_y);
    wire write_y = (state==CONVERT_STORE && coord_index==1) ||
                   (write_bound && clip_y) || (write_other && !clip_y);
    wire write_q = ram_write && !retained;
    wire fixed_t grid_value = $signed(store_value);
    logic [4:0] held_slot;
    always_ff @(posedge clk) begin
        if (ram_write) begin
            slots[ram_address] <= retained ? held_slot : fresh_slot;
            if (ram_address[2:0]==0) first_slot <= retained ? held_slot : fresh_slot;
            last_slot <= retained ? held_slot : fresh_slot;
        end
        if (ram_read) following_slot <= slots[following_index];
        if (write_x) begin
            vx[fresh_slot] <= grid_value[39:0];
            high_x <= grid_value[47:40];
        end
        if (write_y) begin
            vy[fresh_slot] <= grid_value[39:0];
            high_y <= grid_value[47:40];
        end
        if (write_q) begin
            vq[fresh_slot] <= store_value[39:0];
            tails[fresh_slot] <= {high_x,high_y,store_value[47:40]};
        end
        if (prev_read) prev_vertex <= ram_q;
        if (ram_read) begin
            held_slot <= source_slot;
            ram_q.x[39:0] <= vx[source_slot];
            ram_q.y[39:0] <= vy[source_slot];
            ram_q.q[39:0] <= vq[source_slot];
            {ram_q.x[47:40],ram_q.y[47:40],ram_q.q[47:40]} <= tails[source_slot];
        end
    end
`ifdef VERILATOR
    wire [2:0] prev_slot = state==EDGE_LAST ? 3'(input_count-1'b1) :
                           state==FAN_ROOT ? 3'd0 : pair_index;
    wire [4:0] prev_address = slots[{input_bank,prev_slot}];
    assert property (@(posedge clk) disable iff(reset)
        prev_read |-> ram_q=={tails[prev_address][23:16],vx[prev_address],
                              tails[prev_address][15:8],vy[prev_address],
                              tails[prev_address][7:0],vq[prev_address]});
    // The old two-bank recipe independently checks every logical read,
    // including endpoints retained over multiple clipping planes.
    vertex_t original [16], expected;
    logic [31:0] occupied;
    always_ff @(posedge clk) if (!reset) begin
        if (state==CONVERT_STORE) begin
            if (coord_index==0) intersection.x <= store_value;
            if (coord_index==1) intersection.y <= store_value;
        end
        if (state==EDGE_PAIR && crossing) begin
            if (clip_y) intersection.y <= limit;
            else intersection.x <= limit;
        end
        if (state==INTERPOLATE && high_phase && !interp_q) begin
            if (clip_y) intersection.x <= alu[W-1:0];
            else intersection.y <= alu[W-1:0];
        end
    end
    always_ff @(posedge clk) if(!reset) begin
        assert ($onehot0({write_x,write_y,write_q,ram_read}));
        if(write_x||write_y) assert(!occupied[fresh_slot]);
        if(write_bound) assert(grid_value==limit);
        if(write_q) begin
            assert({high_x,vx[fresh_slot]}==ram_data.x && {high_y,vy[fresh_slot]}==ram_data.y);
        end
    end
    always_ff @(posedge clk) begin
        if (reset || (state==IDLE && start)) occupied <= 0;
        else if (ram_write && !retained) begin
            assert (!occupied[fresh_slot]);
            occupied[fresh_slot] <= 1;
        end
        if (!reset && ram_write) begin
            if (retained) assert (occupied[held_slot]);
            original[ram_address] <= retained ? next_vertex : ram_data;
        end
        if (!reset && ram_read) begin
            assert (!ram_write && source_slot==slots[ram_address]);
            assert (occupied[source_slot]);
            expected <= original[ram_address];
        end
    end
    assert property (@(posedge clk) disable iff(reset) ram_read |=> ram_q==expected);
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
                    0: begin coord_index<=1; end
                    1: begin coord_index<=2; end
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
                    state<=CROSS_DISTANCE;
                end else state<=next_inside ? PUSH_ENDPOINT : NEXT_PAIR;
            end
            CROSS_DISTANCE: state<=CROSS_DIVISOR;
            CROSS_DIVISOR: state<=COORD_DELTA;
            COORD_DELTA: begin
                coord_negative<=delta_negative;
                remaining<=7'(W);
                state<=delta_negative ? COORD_ABS : MUL;
            end
            COORD_ABS: state<=MUL;
            MUL: begin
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
                remaining<=remaining-1'b1;
                if(remaining==1) state<=ROUND_OFFSET;
            end
            ROUND_OFFSET: begin round_latched<=round_up; state<=INTERPOLATE; end
            INTERPOLATE: begin
                // Strict 0<distance/divisor<1 guarantees that the rounded
                // final fixed value lies between the two input endpoints.
                if(!interp_q) begin
                    interp_q<=1;
                    state<=COORD_DELTA;
                end else begin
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
            FAN_PREV: begin state<=EMIT; end
            EMIT: if(out_ready) begin
                if(out_last) state<=FINISH;
                else begin fan_index<=fan_index+1'b1; end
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

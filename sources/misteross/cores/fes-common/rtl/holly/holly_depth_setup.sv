// Screen-space reciprocal-depth coefficients. Independent operations enter
// the registered native FP32 add/subtract and multiply units every clock.
// The two copies of scratch RAM provide two reads and one common write.
module holly_depth_setup (
    input logic clk, reset, cancel, start,
    output logic ready, load_ready, plane_valid, failed,
    input logic load_valid, input logic [31:0] load_data,
    output logic [31:0] x0, y0, q0, gradient_x, gradient_y
);
    typedef enum logic [2:0] {IDLE,LOAD,EDGES,PLANE,GRADIENTS,RESIDENT,FAILED} state_t;
    typedef enum logic [1:0] {NONE,SUBTRACT,MULTIPLY} op_t;
    typedef struct packed {op_t op; logic [4:0] a,b;} ins_t;
    // A vertex word lives at {vertex,axis}. An operation issued in PLANE
    // slot n returns in slot n+2, which is also its scratch address. The
    // reciprocal returns in slot 20 and replaces AY, which is then dead.
    localparam logic [4:0] X0=0,Y0=1,Q0=2,X1=4,Y1=5,Q1=6,X2=8,Y2=9,Q2=10,
        AX=18,BY=19,AY=20,BX=21,P0=22,AZ=23,P1=24,BZ=25,P2=26,
        P3=28,P4=29,P5=30,NUMX=31,NUMY=17,INV=20;
    // Only the launch bit waits on arbitration. The first accepted
    // word still uses LOAD on the clock immediately after start.
    state_t phase;
    logic first_load;
    wire state_t state = first_load ? LOAD : phase;
    logic [4:0] pc;
    logic [3:0] index;
    logic [1:0] anchor;
    // Fold the extents in edge order. Strict improvement keeps the
    // earliest edge on ties. Use the same scratch memories for both
    // Q comparisons after all vertex words have arrived.
    // The first edge folds into BEST_EXTENT. If the second edge wins,
    // its two axes stay in LAST_EXTENT_X and BEST_EXTENT, and the third
    // edge is below their maximum when it is below either one.
    logic [30:0] last_extent_x, best_extent;
    logic [2:0] folded;
    logic best_edge, smaller_x, smaller_last;
    logic best_le;
    wire [1:0] shortest = smaller_last ? 2 : {1'b0,best_edge};
    wire [1:0] shortest_end = shortest==2 ? 0 : shortest+1'b1;
    wire running = !(reset || cancel);
    assign ready = running && (state==IDLE || state==RESIDENT || state==FAILED);
    always_ff @(posedge clk) first_load <= start && ready;
    assign load_ready = running && state==LOAD;
    assign plane_valid = running && state==RESIDENT;
    assign failed = running && state==FAILED;

    function automatic ins_t subtract(input logic [4:0] a,b);
        return {SUBTRACT,a,b};
    endfunction
    function automatic ins_t product(input logic [4:0] a,b);
        return {MULTIPLY,a,b};
    endfunction
    ins_t issue;
    always_comb begin
        issue='0;
        case (state)
            // Each edge consumes words already visible from scratch.
            // A bubble in the load stream leaves the issue slot empty.
            // Edge results update only the extent fold, not the RAM.
            LOAD: begin
                case (index)
                    Y1[3:0]: issue=subtract(X1,X0);
                    Q1[3:0]: issue=subtract(Y1,Y0);
                    Y2[3:0]: issue=subtract(X2,X1);
                    Q2[3:0]: issue=subtract(Y2,Y1);
                    default:;
                endcase
                if (!load_valid) issue.op=NONE;
            end
            EDGES: case(pc)
                0: issue=subtract(X0,X2);
                1: issue=subtract(Y0,Y2);
                // Both ports are free after Y2. Compare the Q values
                // for the first two edges' winner, then for edge two.
                // Neither address rotation nor FP issue is enabled.
                2: begin
                    issue.a=best_edge ? Q1 : Q0;
                    issue.b=best_edge ? Q2 : Q1;
                end
                3: begin issue.a=Q2; issue.b=Q0; end
                default:;
            endcase
            PLANE: case(pc)
                0: issue=subtract(X1,X0);
                1: issue=subtract(Y2,Y0);
                2: issue=subtract(Y1,Y0);
                3: issue=subtract(X2,X0);
                4: issue=product(AX,BY);
                5: issue=subtract(Q1,Q0);
                6: issue=product(AY,BX);
                7: issue=subtract(Q2,Q0);
                8: issue=product(AZ,BY);
                9: issue=subtract(P0,P1);
                10: issue=product(BZ,AY);
                11: issue=product(AX,BZ);
                12: issue=product(BX,AZ);
                13: issue=subtract(P2,P3);
                15: issue=subtract(P4,P5);
                default:;
            endcase
            GRADIENTS: case(pc)
                0: issue=product(NUMX,INV);
                1: issue=product(NUMY,INV);
                // Two words of the memo key come from scratch at publication.
                2: begin issue.a=Y2; issue.b=Y1; end
                default:;
            endcase
            default:;
        endcase
    end

    // In the export slots read the three anchor words while the reciprocal
    // is in flight. Rotate only vertex addresses, leaving scratch untouched.
    wire exporting=state==PLANE && pc>=16 && pc<=18;
    wire [4:0] a_index=exporting ? {3'b0,pc[1:0]} : issue.a;
    wire [1:0] turn=state==PLANE ? anchor : 2'd0;
    function automatic logic [4:0] rotated(input logic [4:0] addr, input logic [1:0] by);
        logic [1:0] vertex;
        case ({addr[3:2],by})
            4'b0001,4'b0100,4'b1010: vertex=1;
            4'b0010,4'b0101,4'b1000: vertex=2;
            default: vertex=0;
        endcase
        return {addr[4],addr[4] ? addr[3:2] : vertex,addr[1:0]};
    endfunction
    wire [4:0] read_a=rotated(a_index,turn), read_b=rotated(issue.b,turn);
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] a_mem[32],b_mem[32];
    logic [31:0] a_q,b_q;
    wire q_in_order = a_q[30:0] <= b_q[30:0];
    wire first_le = smaller_last ? q_in_order : best_le;
    op_t op1;
    logic valid2,multiply2;
    logic [31:0] add_result,mul_result;
    // Setup stops at the first rejected or non-normal value. Until then
    // a zero exponent means zero.
    wire azero=a_q[30:23]==0, bzero=b_q[30:23]==0;
    // After an overflow the plane is already lost, but its remaining
    // latency still follows the determinant. Zero times infinity stays
    // zero by making the other factor finite.
    wire [31:0] factor_a={a_q[31:24],a_q[23] && !bzero,a_q[22:0]};
    wire [31:0] factor_b={b_q[31:24],b_q[23] && !azero,b_q[22:0]};
    dsp_add adder(.clk,.ena(3'b111),.fp32_adder_a(a_q),.fp32_adder_b({!b_q[31],b_q[30:0]}),.fp32_result(add_result),
        .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    dsp_mul multiplier(.clk,.ena(3'b111),.fp32_mult_a(factor_a),.fp32_mult_b(factor_b),.fp32_result(mul_result),
        .fp32_mult_inexact(),.fp32_mult_invalid(),.fp32_mult_overflow(),.fp32_mult_underflow());

    // Detect exact-zero results before the atom so a nonzero result
    // flushed to zero can be identified as outside the supported range.
    // The atoms return the exact value. Only the sign of a zero is kept here.
    wire equal_inputs=a_q==b_q;
    logic zero2,sign2,underflow2;
    wire [8:0] exponent_sum={1'b0,a_q[30:23]}+{1'b0,b_q[30:23]};
    wire add_sign=zero2 ? sign2 : add_result[31];
    wire mul_sign=zero2 ? sign2 : mul_result[31];
    // Edge and determinant results always come from the adder, and the
    // gradients from the multiplier.
    wire [30:0] extent=add_result[30:0];
    // A strict reduction of max(|X|, |Y|) needs both axes below
    // the previous extent. Consume each comparison as its result
    // arrives. The last edge needs only its Boolean outcome.
    wire below_best = extent < best_extent;
    wire below_x = extent < last_extent_x;
    wire smaller_axis = below_best || (best_edge && below_x);
    wire add_range=add_result[30:23]==0 || (&add_result[30:23]);
    wire mul_range=mul_result[30:23]==0 || (&mul_result[30:23]);
    wire bad_result=underflow2 || (!zero2 && (multiply2 ? mul_range : add_range));
    wire loading=load_ready && load_valid;

    wire rec_start=state==PLANE && pc==11;
    // The unit holds its value until the last slot writes it to scratch.
    wire rec_take=state==PLANE && pc==20;
    logic rec_ready,rec_done,rec_bad;
    logic [31:0] reciprocal;
    holly_point_recip_normal #(.THREE_BITS(1'b1)) reciprocal_unit(.clk,.reset,.cancel,.in_valid(rec_start),
        .in_ready(rec_ready),.operand(add_result),.out_valid(rec_done),.out_ready(rec_take),.declined(rec_bad),.value(reciprocal));
    wire [4:0] write_address=loading ? {1'b0,index} : {1'b1,pc[3:0]};
    logic [31:0] write_data;
    always_comb begin
        case ({loading || rec_take, loading || (!rec_take && multiply2)})
            2'b11: write_data=load_data;
            2'b10: write_data=reciprocal;
            2'b01: write_data={mul_sign,mul_result[30:0]};
            default: write_data={add_sign,add_result[30:0]};
        endcase
    end
    wire q_word=index[1];
    wire invalid_load=(&load_data[30:23]) || (load_data[30:23]=='0 && load_data[22:0]!='0)
                       || (q_word && load_data[31] && load_data[30:23]!='0);
    logic invalid_input,invalid_math;

    // Memoize only successful planes. Screen-space coefficients depend
    // on all nine words in order, never the tile or physical ISP address.
    // The fold selects a slot only. Require a bit-exact key for reuse.
    localparam int SLOTS = 512;
    typedef struct packed {
        // Nine words less the low nine bits of the first. Those bits are
        // fixed by the slot and the other words, since the fold is a
        // rotated exclusive or.
        logic [278:0] key;
        // The three anchor words are already in the nine-word key.
        logic [1:0] anchor;
        logic [63:0] gradients;
    } entry_t;
    (* ramstyle="M20K" *) entry_t planes [SLOTS];
    entry_t candidate;
    logic cached_export;
    // Clear one group per clock after reset. The first publication
    // needs more than 32 clocks, so no entry can be valid before the
    // last clear. The mask read at lookup is stable until this same
    // setup publishes.
    (* ramstyle="MLAB, no_rw_check" *) logic [15:0] valid_masks[32];
    logic [5:0] cleared;
    wire masks_ready = cleared[5];
    logic [15:0] lookup_mask;
    logic mask_live;
    wire [15:0] valid_word = mask_live ? lookup_mask : 16'b0;
    wire candidate_valid = valid_word[slot[3:0]];
    // Y1 and Y2 are on the scratch ports both for the compare and for the
    // publication. The shift register holds the other seven words, each
    // rotated by nine so that the low bits of X0 are the ones shifted out.
    logic [214:0] key_words;
    wire [278:0] key = {key_words,b_q,a_q};
    logic [8:0] slot;
    wire [8:0] fold = load_data[8:0] ^ load_data[17:9] ^
                      load_data[26:18] ^ {load_data[31:27],4'b0};
    wire [8:0] next_slot = (index == X0[3:0] ? 9'd0 : {slot[6:0],slot[8:7]}) ^ fold;
    wire lookup = loading && index == Q2[3:0];
    wire last_result = state == GRADIENTS && pc == 3;
    wire publish = running && last_result && !invalid_math && !bad_result;
    // Reads only occur in LOAD after clearing. A normal write is
    // possible only in GRADIENTS. No old-data RAM behaviour is needed.
    wire mask_read = lookup && masks_ready;
    wire mask_write = publish || !masks_ready;
    wire reuse = state == EDGES && pc == 0 && candidate_valid && candidate.key == key;
    always_ff @(posedge clk) begin
        if (loading) begin
            slot <= next_slot;
            if (index != Y1[3:0] && index != Y2[3:0]) key_words <= {key_words[182:0],load_data[8:0],load_data[31:9]};
        end
        if (lookup) begin
            candidate <= planes[next_slot];
            mask_live <= masks_ready;
        end
        if (mask_read) lookup_mask <= valid_masks[next_slot[8:4]];
        if (reset) cleared <= '0;
        else if (!masks_ready) cleared <= cleared+1'b1;
        if (publish) planes[slot] <= {key,anchor,gradient_x,mul_sign,mul_result[30:0]};
        if (mask_write)
            valid_masks[masks_ready ? slot[8:4] : cleared[4:0]] <=
                {16{masks_ready}} & (valid_word | (16'b1 << slot[3:0]));
    end
    always_ff @(posedge clk) begin
        if (state==EDGES && pc==0) cached_export<=reuse;
        a_q<=a_mem[read_a];
        b_q<=b_mem[read_b];
        // Slots without a result write a free or dead address.
        if (loading || state==PLANE) begin
            a_mem[write_address]<=write_data;
            b_mem[write_address]<=write_data;
        end
        op1<=running ? issue.op : NONE;
        valid2<=running && op1!=NONE;
        multiply2<=op1==MULTIPLY;
        zero2<=op1==MULTIPLY ? azero || bzero : (azero && bzero) || equal_inputs;
        sign2<=op1==MULTIPLY ? a_q[31]^b_q[31] : a_q[31] && !b_q[31];
        underflow2<=op1==MULTIPLY && !(azero || bzero) && exponent_sum<9'd128;

        if (valid2 && (state==LOAD || state==EDGES)) begin
            folded<=folded+1'b1;
            if (folded==2) last_extent_x<=extent;
            if (folded==0 || (folded==1 && !below_best) || (folded==3 && smaller_x && below_best))
                best_extent<=extent;
            if (folded==0) best_edge<=0;
            if (folded==3) best_edge<=smaller_x && below_best;
            if (!folded[0]) smaller_x<=smaller_axis;
            if (folded==5) smaller_last<=smaller_x && smaller_axis;
        end
        if (valid2 && bad_result) invalid_math<=1;
        if (state==PLANE) begin
            case(pc)
                17: x0<=a_q;
                18: y0<=a_q;
                19: q0<=a_q;
                default:;
            endcase
        end
        if (state==GRADIENTS && pc==2) gradient_x<={mul_sign,mul_result[30:0]};
        if (last_result) gradient_y<={mul_sign,mul_result[30:0]};

        if (!running) begin phase<=IDLE; op1<=NONE; valid2<=0; end
        else case(state)
            IDLE,RESIDENT,FAILED: begin
                // The old work counters are dead once the plane is published.
                index<=0;folded<=0;invalid_input<=0;invalid_math<=0;
            end
            LOAD: if(load_valid) begin
                phase<=LOAD;
                index<=index+(index[1] ? 4'd2 : 4'd1);
                invalid_input<=invalid_input || invalid_load;
                if(index==Q2[3:0]) begin
                    phase<=invalid_input||invalid_load ? FAILED : EDGES;
                    pc<=0;
                    // A rejected input can restart on the very next edge.
                    // Squash the speculative edge operations as on cancel.
                    if(invalid_input||invalid_load) begin op1<=NONE;valid2<=0;end
                end
            end else phase<=LOAD;
            EDGES: if(reuse) begin
                // All nine input words match, including their order.
                // Recover the chosen anchor through the ordinary export
                // slots. A fresh setup cannot replace the scratch until
                // the last word has emerged from the synchronous port.
                anchor <= candidate.anchor;
                {gradient_x,gradient_y} <= candidate.gradients;
                op1 <= NONE;
                phase <= PLANE;
                pc <= 16;
            end else if(pc==4) begin
                anchor<=first_le ? shortest : shortest_end;
                phase<=PLANE;pc<=0;
            end else begin
                if(pc==3) best_le<=q_in_order;
                pc<=pc+1'b1;
            end
            PLANE: if(pc==19 && cached_export) phase<=RESIDENT;
                   else if(pc<20) pc<=pc+1'b1;
                   else if(rec_done) begin
                       phase<=invalid_math || rec_bad ? FAILED : GRADIENTS;
                       pc<=0;
                   end
            GRADIENTS: if(last_result)
                           phase<=invalid_math || bad_result ? FAILED : RESIDENT;
                       else pc<=pc+1'b1;
            default: phase<=IDLE;
        endcase
    end
`ifdef VERILATOR
    logic [287:0] full_key;
    function automatic logic [31:0] turned(input logic [31:0] word);
        return {word[8:0],word[31:9]};
    endfunction
    always_ff @(posedge clk) if (loading) full_key <= {full_key[255:0],load_data};
    wire [95:0] anchor_check = anchor==0 ? full_key[287:192] :
                               anchor==1 ? full_key[191:96] : full_key[95:0];
    assert property (@(posedge clk) disable iff(reset || cancel)
        publish || (cached_export && plane_valid) |->
        anchor<3 && {x0,y0,q0}==anchor_check);
    assert property (@(posedge clk) disable iff(reset || cancel)
        state==PLANE && cached_export |-> pc>=16 && pc<=19 && !loading && !ready);
    logic [511:0] ref_valid;
    logic [287:0] ref_key [SLOTS];
    always_ff @(posedge clk) begin
        if(reset) ref_valid<='0;
        else if(publish) begin ref_valid[slot]<=1; ref_key[slot]<=full_key; end
        if(running && state==EDGES && pc==0) begin
            assert(candidate_valid==ref_valid[slot]);
            assert(reuse==(ref_valid[slot] && ref_key[slot]==full_key));
        end
        if(running && (publish || (state==EDGES && pc==0)))
            assert(key=={full_key[287:265],turned(full_key[255:224]),turned(full_key[223:192]),
                         turned(full_key[191:160]),turned(full_key[127:96]),turned(full_key[95:64]),
                         turned(full_key[31:0]),full_key[159:128],full_key[63:32]});
    end
    assert property (@(posedge clk) !(mask_read && mask_write));
    assert property (@(posedge clk) disable iff(reset) publish |-> masks_ready);
    assert property (@(posedge clk) disable iff(reset||cancel) rec_start |-> rec_ready && valid2 && !multiply2);
    assert property (@(posedge clk) disable iff(reset||cancel)
        issue.op!=NONE && (loading || state==PLANE) |-> read_a!=write_address && read_b!=write_address);
`endif
endmodule

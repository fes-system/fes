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
    typedef struct packed {op_t op; logic [4:0] a,b,d;} ins_t;
    localparam logic [4:0] X0=0,Y0=1,Q0=2,X1=3,Y1=4,Q1=5,X2=6,Y2=7,Q2=8,
        AX=9,AY=10,AZ=11,BX=12,BY=13,BZ=14,P0=15,P1=16,P2=17,P3=18,
        P4=19,P5=20,DET=21,NUMX=22,NUMY=23,INV=24,GX=25,GY=26;
    // Only the launch bit waits on arbitration. The first accepted
    // word still uses LOAD on the clock immediately after start.
    state_t phase;
    logic first_load;
    wire state_t state = first_load ? LOAD : phase;
    logic [4:0] pc;
    logic [3:0] index;
    logic [1:0] anchor;
    // Fold the extents in edge order. Strict improvement keeps the
    // earliest edge on ties. The three depth comparisons use the load
    // stream and the matching words already retained for plane reuse.
    logic [30:0] last_extent_x, best_extent, final_extent;
    logic best_edge;
    logic [2:0] first_le;
    wire [1:0] shortest = final_extent<best_extent ? 2 : {1'b0,best_edge};
    wire [1:0] shortest_end = shortest==2 ? 0 : shortest+1'b1;
    wire running = !(reset || cancel);
    assign ready = running && (state==IDLE || state==RESIDENT || state==FAILED);
    always_ff @(posedge clk) first_load <= start && ready;
    assign load_ready = running && state==LOAD;
    assign plane_valid = running && state==RESIDENT;
    assign failed = running && state==FAILED;

    function automatic ins_t subtract(input logic [4:0] a,b,d);
        return {SUBTRACT,a,b,d};
    endfunction
    function automatic ins_t product(input logic [4:0] a,b,d);
        return {MULTIPLY,a,b,d};
    endfunction
    ins_t issue;
    always_comb begin
        issue='0;
        case (state)
            EDGES: case(pc)
                0: issue=subtract(X1,X0,0);
                1: issue=subtract(Y1,Y0,1);
                2: issue=subtract(X2,X1,2);
                3: issue=subtract(Y2,Y1,3);
                4: issue=subtract(X0,X2,4);
                5: issue=subtract(Y0,Y2,5);
                default:;
            endcase
            PLANE: case(pc)
                0: issue=subtract(X1,X0,AX);
                1: issue=subtract(Y2,Y0,BY);
                2: issue=subtract(Y1,Y0,AY);
                3: issue=subtract(X2,X0,BX);
                4: issue=subtract(Q1,Q0,AZ);
                5: issue=subtract(Q2,Q0,BZ);
                6: issue=product(AX,BY,P0);
                7: issue=product(AY,BX,P1);
                8: issue=product(AZ,BY,P2);
                9: issue=product(BZ,AY,P3);
                10: issue=subtract(P0,P1,DET);
                11: issue=product(AX,BZ,P4);
                12: issue=product(BX,AZ,P5);
                13: issue=subtract(P2,P3,NUMX);
                15: issue=subtract(P4,P5,NUMY);
                default:;
            endcase
            GRADIENTS: case(pc)
                0: issue=product(NUMX,INV,GX);
                1: issue=product(NUMY,INV,GY);
                default:;
            endcase
            default:;
        endcase
    end

    // In the export slots read the three anchor words while the reciprocal
    // is in flight. Rotate only vertex addresses, leaving scratch untouched.
    wire exporting=state==PLANE && pc>=16 && pc<=18;
    wire [4:0] a_index=exporting ? pc-5'd16 : issue.a;
    function automatic logic [4:0] rotated(input logic [4:0] addr);
        if (state!=PLANE || addr>Q2 || anchor==0) return addr;
        if (anchor==1) return addr>=X2 ? addr-5'd6 : addr+5'd3;
        return addr>=X1 ? addr-5'd3 : addr+5'd6;
    endfunction
    wire [4:0] read_a=rotated(a_index), read_b=rotated(issue.b);
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] a_mem[32],b_mem[32];
    logic [31:0] a_q,b_q,inverse;
    logic inverse_available,read_inverse;
    op_t op1;
    logic [4:0] destination1,destination2;
    logic edge1,edge2,valid2,multiply2;
    wire [31:0] rhs=read_inverse ? inverse : b_q;
    wire [31:0] negative_rhs={~rhs[31],rhs[30:0]};
    logic [31:0] add_result,mul_result;
    dsp_add adder(.clk,.ena(3'b111),.fp32_adder_a(a_q),.fp32_adder_b(negative_rhs),.fp32_result(add_result),
        .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    dsp_mul multiplier(.clk,.ena(3'b111),.fp32_mult_a(a_q),.fp32_mult_b(rhs),.fp32_result(mul_result),
        .fp32_mult_inexact(),.fp32_mult_invalid(),.fp32_mult_overflow(),.fp32_mult_underflow());

    // Detect exact-zero operations before the atom so a nonzero result
    // flushed to zero can be identified as outside the supported range.
    wire azero=a_q[30:0]==0, bzero=rhs[30:0]==0;
    wire equal_inputs=a_q==rhs;
    wire zero_or_identity=azero || bzero || (op1==SUBTRACT && equal_inputs);
    wire [31:0] sub_identity=azero && bzero ? {a_q[31] && !rhs[31],31'd0} :
                                  azero ? negative_rhs : bzero ? a_q : 32'd0;
    logic identity2,underflow2;
    logic [31:0] identity_value2;
    wire [8:0] exponent_sum={1'b0,a_q[30:23]}+{1'b0,rhs[30:23]};
    wire [31:0] atom_value=multiply2 ? mul_result : add_result;
    wire [31:0] result=identity2 ? identity_value2 : atom_value;
    wire [30:0] extent = last_extent_x>result[30:0] ? last_extent_x : result[30:0];
    wire bad_result=underflow2 || (!identity2 && (atom_value[30:23]==0 || (&atom_value[30:23])));
    wire write_arithmetic=valid2 && !edge2;
    wire loading=load_ready && load_valid;
    wire [4:0] write_address=loading ? {1'b0,index} : destination2;
    wire [31:0] write_data=loading ? load_data : result;

    wire rec_start=write_arithmetic && destination2==DET;
    logic rec_ready,rec_done,rec_bad;
    logic [31:0] reciprocal;
    holly_point_recip_normal #(.THREE_BITS(1'b1)) reciprocal_unit(.clk,.reset,.cancel,.in_valid(rec_start),
        .in_ready(rec_ready),.operand(result),.out_valid(rec_done),.out_ready(1'b1),.declined(rec_bad),.value(reciprocal));
    wire q_word=index==2 || index==5 || index==8;
    wire invalid_load=(&load_data[30:23]) || (load_data[30:23]=='0 && load_data[22:0]!='0)
                       || (q_word && load_data[31] && load_data[30:0]!='0);
    logic invalid_input,invalid_math;

    // Memoize only successful planes. Screen-space coefficients depend
    // on all nine words in order, never the tile or physical ISP address.
    // The fold selects a slot only. Require a bit-exact key for reuse.
    localparam int SLOTS = 512;
    typedef struct packed {
        logic [287:0] key;
        logic [159:0] plane;
    } entry_t;
    (* ramstyle="M20K" *) entry_t planes [SLOTS];
    entry_t candidate;
    // A group is live only after its first post-reset publication.
    // The mask read at lookup is stable until this same setup publishes.
    (* ramstyle="MLAB" *) logic [15:0] valid_masks[32];
    logic [31:0] live;
    logic [15:0] lookup_mask;
    logic lookup_live;
    wire candidate_valid = lookup_live && lookup_mask[slot[3:0]];
    logic [287:0] key;
    logic [8:0] slot;
    wire [8:0] fold = load_data[8:0] ^ load_data[17:9] ^
                      load_data[26:18] ^ {load_data[31:27],4'b0};
    wire [8:0] next_slot = (index == 0 ? 9'd0 : {slot[6:0],slot[8:7]}) ^ fold;
    wire lookup = loading && index == 8;
    wire publish = running && state == GRADIENTS && write_arithmetic &&
                   destination2 == GY && !invalid_math && !bad_result;
    wire reuse = state == EDGES && pc == 0 && candidate_valid && candidate.key == key;
    always_ff @(posedge clk) begin
        if (loading) begin
            slot <= next_slot;
            key <= {key[255:0],load_data};
        end
        if (lookup) begin
            candidate <= planes[next_slot];
            lookup_mask <= valid_masks[next_slot[8:4]];
            lookup_live <= live[next_slot[8:4]];
        end
        if (reset) live <= '0;
        else if (publish) begin
            planes[slot] <= {key,x0,y0,q0,gradient_x,result};
            valid_masks[slot[8:4]] <= (lookup_live ? lookup_mask : 16'b0) |
                                       (16'b1 << slot[3:0]);
            live[slot[8:4]] <= 1;
        end
    end
    always_ff @(posedge clk) begin
        a_q<=a_mem[read_a];
        b_q<=b_mem[read_b];
        if (running && (loading || write_arithmetic)) begin
            a_mem[write_address]<=write_data;
            b_mem[write_address]<=write_data;
        end
        op1<=running ? issue.op : NONE;
        edge1<=state==EDGES;
        destination1<=issue.d;
        read_inverse<=issue.b==INV;
        valid2<=running && op1!=NONE;
        edge2<=edge1;
        destination2<=destination1;
        multiply2<=op1==MULTIPLY;
        identity2<=zero_or_identity;
        identity_value2<=op1==MULTIPLY ? {a_q[31]^rhs[31],31'd0} : sub_identity;
        underflow2<=op1==MULTIPLY && !(azero || bzero) && exponent_sum<9'd128;

        if (valid2 && edge2) begin
            if (!destination2[0]) last_extent_x<=result[30:0];
            else case (destination2)
                1: begin best_extent<=extent; best_edge<=0; end
                3: if (extent<best_extent) begin best_extent<=extent; best_edge<=1; end
                5: final_extent<=extent;
                default:;
            endcase
        end
        if (rec_done) begin inverse<=reciprocal; inverse_available<=1; end
        if ((valid2 && bad_result) || (rec_done && rec_bad)) invalid_math<=1;
        if (state==PLANE) begin
            case(pc)
                17: x0<=a_q;
                18: y0<=a_q;
                19: q0<=a_q;
                default:;
            endcase
        end
        if (write_arithmetic && destination2==GX) gradient_x<=result;
        if (write_arithmetic && destination2==GY) gradient_y<=result;

        if (!running) begin phase<=IDLE; op1<=NONE; valid2<=0; end
        else case(state)
            IDLE,RESIDENT,FAILED: begin
                // The old work counters are dead once the plane is published.
                index<=0;invalid_input<=0;invalid_math<=0;inverse_available<=0;
            end
            LOAD: if(load_valid) begin
                phase<=LOAD;
                index<=index+1'b1;
                invalid_input<=invalid_input || invalid_load;
                case(index)
                    // Before Q1 or Q2 arrives the preceding Q is two
                    // words behind the tail. At Q2, Q0 is five behind it.
                    5: first_le[0]<=key[94:64]<=load_data[30:0];
                    8: begin
                        first_le[1]<=key[94:64]<=load_data[30:0];
                        first_le[2]<=load_data[30:0]<=key[190:160];
                    end
                    default:;
                endcase
                if(index==8) begin phase<=invalid_input||invalid_load ? FAILED : EDGES;pc<=0;end
            end else phase<=LOAD;
            EDGES: if(reuse) begin
                {x0,y0,q0,gradient_x,gradient_y} <= candidate.plane;
                op1 <= NONE;
                phase <= RESIDENT;
            end else if(pc==8) begin
                anchor<=first_le[shortest] ? shortest : shortest_end;
                phase<=PLANE;pc<=0;
            end else pc<=pc+1'b1;
            PLANE: if(pc<20) pc<=pc+1'b1;
                   else if(inverse_available) begin phase<=invalid_math ? FAILED : GRADIENTS;pc<=0;end
            GRADIENTS: if(write_arithmetic && destination2==GY)
                           phase<=invalid_math || bad_result ? FAILED : RESIDENT;
                       else pc<=pc+1'b1;
            default: phase<=IDLE;
        endcase
    end
`ifdef VERILATOR
    logic [511:0] ref_valid;
    always_ff @(posedge clk) begin
        if(reset) ref_valid<='0;
        else if(publish) ref_valid[slot]<=1;
        if(running && state==EDGES && pc==0) assert(candidate_valid==ref_valid[slot]);
    end
    assert property (@(posedge clk) disable iff(reset||cancel) rec_start |-> rec_ready);
    assert property (@(posedge clk) disable iff(reset||cancel)
        issue.op!=NONE && write_arithmetic |-> read_a!=write_address &&
        (issue.b==INV || read_b!=write_address));
`endif
endmodule

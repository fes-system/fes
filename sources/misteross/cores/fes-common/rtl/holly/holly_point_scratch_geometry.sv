// Compact variant of the raw constant-Q geometry preflight. Accepts each
// mirrored Region vertex word at line rate, then uses a single synchronous
// scratch port and shared compare before publishing canonical coefficients.
module holly_point_scratch_geometry (
    input  logic clk, reset, cancel, release_ctx,
    input  logic replay,
    output logic replay_ready,
    input  logic begin_valid, begin_eligible, begin_anchor_second, begin_exact_vq,
    output logic begin_ready,
    input  logic word_valid,
    output logic word_ready,
    input  logic [31:0] word_data,
    output logic report_valid, report_eligible,
    input  logic report_ready,
    output logic [1:0] anchor_hi,
    output logic source_valid,
    input  logic source_ready,
    output logic [31:0] source
);
    typedef enum logic [4:0] {
        IDLE, COLLECT, Q0, Q1, Q2, Q3, GET_A, GET_B, AB, AC, AC_ALT, PAIR_FIRST, PAIR_SECOND,
        PAIR_COMPARE, REPORT, OUT_READ, OUT_EMIT, HELD
    } state_t;
    state_t state;
    logic [3:0] capture_idx, source_idx;
    logic [2:0] field_idx;
    logic [1:0] vertex_idx, unique_idx[2], lo_idx[2], hi_idx[2];
    logic axis, anchor_second, exact_vq,rejected, report_ok, ab_equal, ab_before;
    logic [31:0] peek, left_operand;
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] scratch [16];

    function automatic logic scalar_ok(input logic [31:0] f);
        scalar_ok = f==0 || (f[30:23]>=8'd63 && f[30:23]<=8'd143);
    endfunction
    // Exact viewport table coverage. No fractional, negative or
    // out-of-range screen coordinate enters the VQ producer. The linear
    // caption policy is unaffected, including its fractional geometry.
    function automatic logic certified_xy(input logic [31:0] f, input logic vertical);
        logic [3:0] pow2;
        pow2=f[26:23]+4'd1;
        certified_xy=f==0 || (!f[31] && (f[30:23]>=8'd127) &&
            (f[30:0]<=(vertical ? 31'h43f00000 : 31'h44200000)) &&
            f[13:0]==0 && (f[22:14] & (9'h1ff >> pow2))==0);
    endfunction
    function automatic logic [3:0] address(input logic [1:0] v,
                                           input logic [2:0] f);
        address = {v,2'b00} + {2'b0,v} + {1'b0,f};
    endfunction

    assign begin_ready = state==IDLE && !reset && !cancel;
    assign word_ready = state==COLLECT && !reset && !cancel;
    wire reject_final;
    assign report_valid = (state==REPORT || reject_final) && !reset && !cancel;
    assign report_eligible = report_valid && report_ok;
    assign source_valid = state==OUT_EMIT && !reset && !cancel;
    assign source = peek;
    assign replay_ready = state==HELD && !reset && !cancel && !release_ctx;
    // For an admitted right triangle, the two distinct unique vertices
    // determine the orientation. With both unique vertices high, the raw
    // area is negative exactly when (unique X -> unique Y) is a cyclic
    // successor. Inverting one high/low edge negates the area. A sorted
    // strip parity swap changes both first vertex and raw area sign, so
    // after normalizing to CCW in a Y-positive user FBO the first vertex
    // in the fetched [0,1,2] sequence is 1 iff the raw area was negative.
    wire xy_cyclic = (unique_idx[0]==0 && unique_idx[1]==1) ||
                     (unique_idx[0]==1 && unique_idx[1]==2) ||
                     (unique_idx[0]==2 && unique_idx[1]==0);
    wire raw_negative=xy_cyclic ^ (unique_idx[0]==hi_idx[0]) ^ (unique_idx[1]==hi_idx[1]);
    wire [1:0] anchor = {1'b0,exact_vq ? raw_negative : anchor_second};
    for (genvar a=0;a<2;a=a+1) begin : anchors
        assign anchor_hi[a] = anchor==hi_idx[a] ||
                          (anchor!=unique_idx[a] && hi_idx[a]!=unique_idx[a]);
    end

    wire taking = word_ready && word_valid;
    // All equality and ordering operate on one two-word scratch window.
    // A negative binary32 magnitude orders in reverse.
    wire [31:0] lhs = left_operand;
    wire [31:0] rhs = peek;
    wire equal_mag = lhs[30:0]==rhs[30:0];
    wire same_sign = lhs[31]==rhs[31];
    wire lower_mag = lhs[30:0]<rhs[30:0];
    wire equal = same_sign && equal_mag;
    wire earlier = same_sign ? ((lower_mag ^ lhs[31]) && !equal_mag) : lhs[31];
    // This first increment certifies the raw 0/1 atlas quads only. The
    // more general VQ and other arithmetic domains use the scalar path.
    // The compare register is idle during capture. Check the preceding
    // word on the next transfer, preserving its field across input gaps.
    logic [2:0] check_field;
    wire bad_vq_word=exact_vq && ((check_field<=1 && !certified_xy(left_operand,check_field[0])) ||
        (check_field>=3 && left_operand!=32'd0 && left_operand!=32'h3f800000));
    wire bad_word = !scalar_ok(left_operand) || bad_vq_word ||
                    (check_field==2 && (left_operand[31] || left_operand[30:0]==0));
    // The fifteenth check overlaps the first scratch read. A rejected
    // triangle reports on this same cycle even when the sink stalls.
    assign reject_final = state==Q0 && (rejected || bad_word);
    wire [1:0] first_member = unique_idx[axis]==0 ? 2'd1 : 2'd0;
    wire [1:0] second_member = unique_idx[axis]==2 ? 2'd1 : 2'd2;
    wire out_axis = source_idx[1];
    wire [1:0] out_vertex = source_idx[0] ? hi_idx[out_axis] : lo_idx[out_axis];

    logic read_enable;
    logic [3:0] rd;
    always_comb begin
        read_enable = 1;
        case (state)
            Q0: rd=4'd2;
            Q1: rd=4'd7;
            Q2: rd=4'd12;
            GET_A: rd=address(2'd0,{2'b0,axis});
            GET_B, AC: rd=address(2'd1,{2'b0,axis});
            AB: rd=address(2'd2,{2'b0,axis});
            PAIR_FIRST: rd=address(first_member,{2'b0,axis}+3'd3);
            PAIR_SECOND: rd=address(second_member,{2'b0,axis}+3'd3);
            OUT_READ: rd=source_idx==8 ? address(2'd0,3'd2) :
                address(out_vertex,source_idx[2] ? 3'd3+{2'b0,out_axis} : {2'b0,out_axis});
            default: begin read_enable=0; rd=0; end
        endcase
    end
    always_ff @(posedge clk) begin
        if (!reset && !cancel && read_enable) peek<=scratch[rd];
        if (taking) scratch[capture_idx]<=word_data;
    end
    always_ff @(posedge clk) begin
        if (reset || cancel || release_ctx) begin
            state<=IDLE;
            report_ok<=0;
        end else case (state)
            IDLE: if(begin_valid) begin
                state<=begin_eligible ? COLLECT : REPORT;
                anchor_second<=begin_anchor_second; exact_vq<=begin_exact_vq;
                field_idx<=0;
                capture_idx<=0;
                vertex_idx<=0;
                axis<=0;
                rejected<=0;
                report_ok<=0;
            end
            COLLECT: if(taking) begin
                capture_idx<=capture_idx+1'b1;
                left_operand<=word_data;
                check_field<=field_idx;
                if(capture_idx!=0 && bad_word) rejected<=1;
                if(field_idx==4) begin
                    field_idx<=0;
                    vertex_idx<=vertex_idx+1'b1;
                    if(vertex_idx==2) state<=Q0;
                end else field_idx<=field_idx+1'b1;
            end
            // Check the two later Q values against the first, using their
            // committed scratch copies. No raw-data or Q word mux is kept.
            Q0: if(reject_final) begin
                if(report_ready) begin
                    source_idx<=0;
                    state<=IDLE;
                end else state<=REPORT;
            end else state<=Q1;
            Q1: begin left_operand<=peek; state<=Q2; end
            Q2: state<=equal ? Q3 : REPORT;
            Q3: state<=equal ? GET_A : REPORT;
            GET_A: state<=GET_B;
            GET_B: begin left_operand<=peek; state<=AB; end
            AB: begin ab_equal<=equal; ab_before<=earlier; state<=AC; end
            AC: begin
                if(ab_equal) begin
                    unique_idx[axis]<=2;
                    lo_idx[axis]<=earlier ? 2'd0 : 2'd2;
                    hi_idx[axis]<=earlier ? 2'd2 : 2'd0;
                    state<=equal ? REPORT : PAIR_FIRST;
                end else if(equal) begin
                    unique_idx[axis]<=1;
                    lo_idx[axis]<=ab_before ? 2'd0 : 2'd1;
                    hi_idx[axis]<=ab_before ? 2'd1 : 2'd0;
                    state<=PAIR_FIRST;
                end else begin
                    left_operand<=peek;
                    state<=AC_ALT;
                end
            end
            AC_ALT: begin
                unique_idx[axis]<=0;
                lo_idx[axis]<=ab_before ? 2'd0 : 2'd1;
                hi_idx[axis]<=ab_before ? 2'd1 : 2'd0;
                state<=equal ? PAIR_FIRST : REPORT;
            end
            PAIR_FIRST: state<=PAIR_SECOND;
            PAIR_SECOND: begin left_operand<=peek; state<=PAIR_COMPARE; end
            PAIR_COMPARE: begin
                if(!equal) state<=REPORT;
                else if(!axis) begin axis<=1; state<=GET_A; end
                else begin
                    report_ok<=unique_idx[0]!=unique_idx[1];
                    state<=REPORT;
                end
            end
            REPORT: if(report_ready) begin
                source_idx<=0;
                state<=report_ok ? OUT_READ : IDLE;
            end
            OUT_READ: state<=OUT_EMIT;
            OUT_EMIT: if(source_ready) begin
                source_idx<=source_idx+1'b1;
                state<=source_idx==8 ? HELD : OUT_READ;
            end
            HELD: if(replay) begin source_idx<=0; state<=OUT_READ; end
            default: state<=IDLE;
        endcase
    end
endmodule

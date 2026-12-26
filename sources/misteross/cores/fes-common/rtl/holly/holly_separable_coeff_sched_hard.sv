// A bounded, single-context affine coefficient setup schedule, no cache.
// Existing point token/raw geometry owner must prequalify, order and stream
// exactly [xlo,xhi,ylo,yhi,ulo,uhi,vlo,vhi,positive_q] after start. l/h
// refer to raw XY ordering, not UV values. The source winding's vertex 0
// is identified by the two anchor_hi bits. Both shape and rounded viewport
// numeric guards must pass before any completed coefficient publication.
module holly_separable_coeff_sched_hard #(
    parameter logic [31:0] XSCALE=32'h3b4ccccd,
    parameter logic [31:0] YSCALE=32'h3b888889,
    parameter logic [31:0] XHALF=32'h43a00000,
    parameter logic [31:0] YHALF=32'h43700000,
    parameter bit ENABLE_EXACT_VQ=0
) (
    input logic clk, reset, cancel, start, eligible,
    input logic [1:0] anchor_hi,
    input logic exact_vq,
    input logic source_valid,
    output logic source_ready,
    input logic [31:0] source,
    output logic ready, done, unsupported,
    input logic coeff_read,
    input logic [3:0] coeff_addr,
    output logic [31:0] coeff_data,
    output logic request_valid,
    input logic request_ready,
    output logic [2:0] request_op,
    output logic [31:0] request_lhs, request_rhs,
    input logic result_valid,
    output logic result_ready,
    input logic result_declined,
    input logic [31:0] result_value
);
    localparam logic [2:0] ADD=0, SUB=1, MUL=2, RECIP=4;
    localparam logic [3:0] XLO=0, XHI=1, YLO=2, YHI=3, ULO=4, UHI=5, VLO=6, VHI=7, Q=8,
                           DX=9, DY=10, INV_AREA=11, DU=12, DV=13, CX=14, CY=15;
    localparam logic [4:0] ONE=16, HALF=17, XS=18, YS=19, XH=20, YH=21;
    typedef enum logic [2:0] {IDLE, LOAD, LOAD_VIEWPORT, READ1, READ2, ISSUE, WAIT_RESULT} state_t;
    typedef struct packed {logic [2:0] op; logic [4:0] lhs,rhs; logic [3:0] dst;} ins_t;
    state_t state;
    ins_t micro;
    logic [5:0] pc;
    logic [1:0] anchor;
    logic [3:0] word_idx;
    logic exact_vq_q;
    logic [31:0] lhs_q, rd_q, constant_q;
    logic constant_selected;

    // One ordinary single-context 16x32 scratch, one synchronous read and
    // write. No second read port, no coefficient key/way RAM.
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] scratch [0:15];
    wire output_read=state==IDLE && coeff_read;
    wire read_en = state==READ1 || state==READ2 || output_read;
    wire [4:0] read_idx = output_read ? {1'b0,coeff_addr} :
                          state==READ1 ? micro.lhs : micro.rhs;
    assign coeff_data=rd_q;
    wire viewport_product = (pc<16) && pc[1:0]==0;
    wire viewport_negative = result_value[31];
    wire [30:0] viewport_abs = result_value[30:0];
    // The viewport accepts values from -1 to +2 inclusive. Compare
    // exponents directly and test the fraction only at either limit.
    wire [7:0] vp_exp = viewport_abs[30:23];
    wire vp_fraction = |viewport_abs[22:0];
    wire bad_viewport = viewport_product && (vp_exp[7] ?
        (viewport_negative || (|vp_exp[6:0]) || vp_fraction) :
        (viewport_negative && (&vp_exp[6:0]) && vp_fraction));
    wire bypass_cancellation = viewport_product && !viewport_negative &&
        (vp_exp[7] || (&vp_exp[6:1]));
    wire load_xy=ENABLE_EXACT_VQ && exact_vq_q && word_idx<4;
    wire vp_in_ready,vp_valid,vp_declined;
    wire [31:0] vp_word;
    if (ENABLE_EXACT_VQ) begin : certified_viewport
        holly_caption_integer_viewport prepare_xy (
            .clk,.reset,.cancel,.in_valid(state==LOAD && load_xy && source_valid),
            .in_axis_y(word_idx[1]),.in_raw(source),.in_ready(vp_in_ready),
            .out_valid(vp_valid),.out_declined(vp_declined),.out_word(vp_word),
            .out_ready(state==LOAD_VIEWPORT));
    end else begin : caption_legacy_only
        assign {vp_in_ready,vp_valid,vp_declined,vp_word}='0;
    end
    wire load_word=source_ready && source_valid && !load_xy;
    wire load_prepared_xy=state==LOAD_VIEWPORT && vp_valid && !vp_declined;
    wire write_en = !reset && !cancel && (load_word || load_prepared_xy ||
                    (result_ready && result_valid && !result_declined && !bad_viewport && !bad_extent && pc<=36));
    wire [3:0] write_idx = (state==LOAD || state==LOAD_VIEWPORT) ? word_idx : micro.dst;
    wire [31:0] write_data = state==LOAD ? source : state==LOAD_VIEWPORT ? vp_word : result_value;
    wire [31:0] operand = constant_selected ? constant_q : rd_q;
    wire bad_extent = (pc==16 || pc==17) && (viewport_negative || (!(|vp_exp) && !vp_fraction));
    logic [31:0] rd_literal;
    always_comb begin
        case (read_idx)
            ONE: rd_literal=32'h3f800000;
            HALF: rd_literal=32'h3f000000;
            XS: rd_literal=XSCALE;
            YS: rd_literal=YSCALE;
            XH: rd_literal=XHALF;
            YH: rd_literal=YHALF;
            default: rd_literal=32'd0;
        endcase
    end
    always_ff @(posedge clk) begin
        if (read_en && !read_idx[4]) rd_q <= scratch[read_idx[3:0]];
        if (read_en) begin constant_selected <= read_idx[4]; constant_q <= rd_literal; end
        if (write_en) scratch[write_idx] <= write_data;
    end
    function automatic ins_t instruction(input logic [2:0] op, input logic [4:0] lhs,rhs, input logic [3:0] dst);
        instruction = {op,lhs,rhs,dst};
    endfunction
    function automatic ins_t viewport(input logic [2:0] op, input logic [3:0] vertex, input logic [4:0] operand_id);
        viewport = instruction(op,{1'b0,vertex},operand_id,vertex);
    endfunction
    always_comb begin
        case (pc)
            0:micro=viewport(MUL,XLO,XS);
            1:micro=viewport(SUB,XLO,ONE);
            2:micro=viewport(ADD,XLO,ONE);
            3:micro=viewport(MUL,XLO,XH);
            4:micro=viewport(MUL,XHI,XS);
            5:micro=viewport(SUB,XHI,ONE);
            6:micro=viewport(ADD,XHI,ONE);
            7:micro=viewport(MUL,XHI,XH);
            8:micro=viewport(MUL,YLO,YS);
            9:micro=viewport(SUB,YLO,ONE);
            10:micro=viewport(ADD,YLO,ONE);
            11:micro=viewport(MUL,YLO,YH);
            12:micro=viewport(MUL,YHI,YS);
            13:micro=viewport(SUB,YHI,ONE);
            14:micro=viewport(ADD,YHI,ONE);
            15:micro=viewport(MUL,YHI,YH);
           16:micro=instruction(SUB,{1'b0,XHI},{1'b0,XLO},DX);
           17:micro=instruction(SUB,{1'b0,YHI},{1'b0,YLO},DY);
           18:micro=instruction(MUL,{1'b0,DX},{1'b0,DY},INV_AREA);
           19:micro=instruction(RECIP,{1'b0,INV_AREA},ONE,INV_AREA);
           20:micro=instruction(MUL,{1'b0,DX},{1'b0,INV_AREA},DX);
           21:micro=instruction(MUL,{1'b0,DY},{1'b0,INV_AREA},DY);
           22:micro=instruction(MUL,{1'b0,ULO},{1'b0,Q},ULO);
           23:micro=instruction(MUL,{1'b0,UHI},{1'b0,Q},UHI);
           24:micro=instruction(MUL,{1'b0,VLO},{1'b0,Q},VLO);
           25:micro=instruction(MUL,{1'b0,VHI},{1'b0,Q},VHI);
           26:micro=instruction(SUB,{1'b0,UHI},{1'b0,ULO},DU);
           27:micro=instruction(SUB,{1'b0,VHI},{1'b0,VLO},DV);
           28:micro=instruction(MUL,{1'b0,DU},{1'b0,DY},DU);
           29:micro=instruction(MUL,{1'b0,DV},{1'b0,DX},DV);
           30:micro=instruction(SUB,anchor[0] ? {1'b0,XHI}:{1'b0,XLO},HALF,CX);
           31:micro=instruction(SUB,anchor[1] ? {1'b0,YHI}:{1'b0,YLO},HALF,CY);
           32:micro=instruction(MUL,{1'b0,DU},{1'b0,CX},CX);
           33:micro=instruction(MUL,{1'b0,DV},{1'b0,CY},CY);
           34:micro=instruction(SUB,anchor[0] ? {1'b0,UHI}:{1'b0,ULO},{1'b0,CX},XLO);
           35:micro=instruction(SUB,anchor[1] ? {1'b0,VHI}:{1'b0,VLO},{1'b0,CY},XHI);
           default:micro=instruction(RECIP,{1'b0,Q},ONE,Q);
        endcase
    end
    assign ready=state==IDLE && !reset && !cancel;
    assign source_ready=state==LOAD && !reset && !cancel && (!load_xy || vp_in_ready);
    assign request_valid = !reset && !cancel && state == ISSUE;
    assign request_op = micro.op;
    assign request_lhs = lhs_q;
    assign request_rhs = operand;
    assign result_ready = !reset && !cancel && state == WAIT_RESULT;
    always_ff @(posedge clk) begin
        if (reset || cancel) begin
            state<=IDLE; done<=0; unsupported<=0;
        end else begin
            done<=0; unsupported<=0;
            case (state)
                IDLE: if(start) begin
                    if(!eligible) begin done<=1; unsupported<=1; end
                    else begin anchor<=anchor_hi; exact_vq_q<=ENABLE_EXACT_VQ && exact_vq; pc<=0; word_idx<=0; state<=LOAD; end
                end
                LOAD: if(source_valid && source_ready) begin
                    if(load_xy) state<=LOAD_VIEWPORT;
                    else if(word_idx==Q) begin
                        if(exact_vq_q) pc<=6'd16;
                        state<=READ1;
                    end else word_idx<=word_idx+1'b1;
                end
                LOAD_VIEWPORT: if(vp_valid) begin
                    if(vp_declined) begin done<=1; unsupported<=1; state<=IDLE; end
                    else begin word_idx<=word_idx+1'b1; state<=LOAD; end
                end
                READ1: state<=READ2;
                READ2: begin lhs_q<=operand; state<=ISSUE; end
                ISSUE: if (request_ready) state<=WAIT_RESULT;
                WAIT_RESULT: if(result_valid && result_ready) begin
                    if (result_declined || bad_extent || bad_viewport) begin done<=1; unsupported<=1; state<=IDLE; end
                    else begin
                        // Retain results in the same RAM: base 0/1, slope 12/13,
                        // inverse Q 8. The caller only reads after a successful done.
                        if(pc==36) begin done<=1; state<=IDLE; end
                        else begin
                            // For previously rounded u>=1/2, u-1 was exact.
                            // The other path rebases by exact 1+RN32(u-1).
                            pc<=pc+(bypass_cancellation ? 6'd3 : 6'd1);
                            state<=READ1;
                        end
                    end
                end
                default: state<=IDLE;
            endcase
        end
    end
endmodule

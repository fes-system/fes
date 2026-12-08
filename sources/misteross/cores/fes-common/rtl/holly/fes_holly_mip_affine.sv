// Shared triangle footprint for mipmapped sprites and polygons. Texture
// coordinates remain perspective-correct in the sampler. Only the mip
// selector uses affine UV gradients, so visible spans can reuse one level.
module fes_holly_mip_affine (
    input logic clk, reset, valid,
    input logic [46:0] area,
    input logic signed [2:0][27:0] ddx, ddy,
    input logic [1:0] uv_half,
    input logic signed [2:0][17:0] u, v,
    input logic [2:0] base_size, tag,
    input logic [3:0] bias,
    output logic ready, out_valid,
    output logic [2:0] out_tag,
    output logic [3:0] reduction
);
    typedef logic signed [46:0] sum_t;
    typedef enum logic [2:0] {IDLE, DOT, SQUARES, WEIGHT, COMPARE} state_t;
    state_t state;
    assign ready = state == IDLE && !reset;
    logic [2:0][27:0] dxq, dyq;
    logic signed [2:0][17:0] uq, vq;
    logic [1:0] uv_half_q;
    logic [1:0] vertex, dot_vertex;
    logic axis, dot_axis, dot_valid;
    wire signed [27:0] coeff = $signed(axis ? dyq[vertex] : dxq[vertex]);
    (* multstyle = "dsp" *) logic signed [45:0] du, dv;
    sum_t up, vp;
    wire sum_t unext = sum_t'(du) + (dot_vertex == 0 ? 47'sd0 : up);
    wire sum_t vnext = sum_t'(dv) + (dot_vertex == 0 ? 47'sd0 : vp);
    wire [46:0] uabs = $unsigned(unext[46] ? -unext : unext) << uv_half_q[0];
    wire [46:0] vabs = $unsigned(vnext[46] ? -vnext : vnext) << uv_half_q[1];
    logic [46:0] mags [5], merged;
    logic [2:0] issue, sq_index;
    logic sq_valid;
    (* multstyle = "dsp" *) logic [31:0] square;
    logic [31:0] area2, firstx, firsty;
    logic [32:0] column, row;
    logic [39:0] grad, depth;
    logic [7:0] bias_squared;
    logic signed [10:0] base_power, scale_power;
    logic [3:0] max_drop;
    logic [2:0] tag_q;

    function automatic logic [5:0] top(input logic [47:0] n);
        logic [2:0] group;
        logic [7:0] b;
        logic [2:0] bit_i;
        group = 0;
        for (int i=1;i<6;i++) if (|n[i*8+:8]) group = 3'(i);
        b = n[{group,3'b0}+:8];
        bit_i = 0;
        for (int i=1;i<8;i++) if (b[i]) bit_i = 3'(i);
        return {group,bit_i};
    endfunction

    function automatic logic [15:0] resize(input logic [46:0] m, input logic [5:0] shift);
        logic [16:0] window;
        window = 17'({m,1'b0} >> shift);
        return window[16:1] + 16'(window[0]);
    endfunction

    // Footprint normalization is only consumed in SQUARES. Reuse its
    // two priority encoders in COMPARE after the squared gradient is ready.
    wire compare_tops = state == COMPARE;
    wire [5:0] shared_area_top = top(compare_tops ? 48'(grad) : {1'b0,mags[0]});
    wire [5:0] shared_uv_top = top(compare_tops ? 48'(depth) : {1'b0,merged});
    wire [5:0] area_top = shared_area_top;
    wire [5:0] uv_top = shared_uv_top;
    wire [5:0] wshift = area_top > 14 ? area_top-6'd14 : 6'd0;
    wire [5:0] gshift = uv_top > 14 ? uv_top-6'd14 : 6'd0;
    wire [15:0] scaled = resize(mags[issue],issue == 0 ? wshift : gshift);
    wire [5:0] lhs_top = shared_area_top, rhs_top = shared_uv_top;
    wire lhs_ge = lhs_top >= rhs_top;
    wire [5:0] align = lhs_ge ? lhs_top-rhs_top : rhs_top-lhs_top;
    wire [39:0] aligned = (lhs_ge ? depth : grad) << align;
    wire less = lhs_ge ? grad < aligned : aligned < depth;
    wire signed [10:0] delta = $signed({5'd0,lhs_top}) - $signed({5'd0,rhs_top})
                              + base_power + scale_power;
    wire signed [10:0] level = (delta >>> 1) - $signed({10'b0,(!delta[0] && less)});
    wire [32:0] max_grad = column >= row ? column : row;


    always_ff @(posedge clk) begin
        out_valid <= !reset && state == COMPARE;
        dot_valid <= !reset && state == DOT && vertex < 3;
        sq_valid <= !reset && state == SQUARES && issue < 5;
        if (reset) begin
            state <= IDLE;
            vertex <= 0;
            axis <= 0;
            issue <= 0;
        end else case (state)
            IDLE: if (valid) begin
                state <= DOT;
                dxq <= ddx;
                dyq <= ddy;
                uv_half_q <= uv_half;
                uq <= u;
                vq <= v;
                vertex <= 0;
                axis <= 0;
                mags[0] <= area;
                merged <= 0;
                max_drop <= 4'd3 + {1'b0,base_size};
                // Select the nearest mip level. Adding one to the squared
                // footprint exponent puts each transition at sqrt(2) * 2^n.
                // Match Flycast's approximate D=1 texture LOD bias.
                base_power <= $signed({7'b0,base_size,1'b1}) -
                              (bias == 4'd1 ? 11'sd30 : 11'sd26);
                bias_squared <= bias*bias;
                tag_q <= tag;
            end
            DOT: begin
                if (vertex < 3) begin
                    du <= coeff * $signed(uq[vertex]);
                    dv <= coeff * $signed(vq[vertex]);
                    dot_axis <= axis;
                    dot_vertex <= vertex;
                    if (vertex == 2 && !axis) begin
                        axis <= 1;
                        vertex <= 0;
                    end else vertex <= vertex + 1'b1;
                end
                if (dot_valid) begin
                    up <= unext;
                    vp <= vnext;
                    if (dot_vertex == 2) begin
                        merged <= merged | uabs | vabs;
                        if (!dot_axis) begin
                            mags[1] <= uabs;
                            mags[3] <= vabs;
                        end else begin
                            mags[2] <= uabs;
                            mags[4] <= vabs;
                            state <= SQUARES;
                            issue <= 0;
                        end
                    end
                end
            end
            SQUARES: begin
                if (issue < 5) begin
                    square <= scaled*scaled;
                    sq_index <= issue;
                    issue <= issue+1'b1;
                    scale_power <= ($signed({5'd0,gshift})-$signed({5'd0,wshift})) <<< 1;
                end
                if (sq_valid) case(sq_index)
                    0: area2 <= square;
                    1: firstx <= square;
                    2: firsty <= square;
                    3: column <= {1'b0,firstx}+{1'b0,square};
                    4: begin row <= {1'b0,firsty}+{1'b0,square}; state <= WEIGHT; end
                    default: ;
                endcase
            end
            WEIGHT: begin grad <= max_grad*bias_squared; depth <= 40'(area2); state <= COMPARE; end
            COMPARE: begin
                if (grad == 0 || depth == 0 || level < 0) reduction <= 0;
                else if (level > $signed({7'b0,max_drop})) reduction <= max_drop;
                else reduction <= level[3:0];
                out_tag <= tag_q;
                state <= IDLE;
            end
            default: state <= IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) valid |-> ready);
`endif
endmodule

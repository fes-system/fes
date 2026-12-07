// Opaque-span mip selection. The three planes are W, U*W and
// V*W, supplied as signed 18-bit block-floating-point mantissas in
// screen-pixel units. U and V keep 14 fractional bits.
module fes_holly_mip_metric (
    input logic clk, reset, valid,
    input logic signed [17:0] w, wx, wy, u, ux, uy, v, vx, vy,
    input logic signed [7:0] w_exponent, uv_exponent,
    input logic [2:0] base_size,  // 0=8x8, 7=1024x1024
    input logic [3:0] bias,       // TSP D adjust in units of 1/4
    input logic [2:0] tag,
    output logic ready, out_valid,
    output logic [2:0] out_tag,
    output logic [3:0] reduction
);
    typedef logic signed [17:0] mant_t;
    typedef enum logic [2:0] {IDLE, PRODUCTS, SQUARES, WEIGHT, COMPARE} state_t;
    state_t state;
    assign ready = state == IDLE && !reset;
    mant_t saved_w, saved_u, saved_v;
    mant_t saved_wx, saved_wy, saved_ux, saved_uy, saved_vx, saved_vy;
    logic [3:0] limit_size;
    logic signed [10:0] power;
    logic [7:0] bias_squared;
    logic [2:0] issue, product_index, square_index;
    logic product_valid, square_valid;
    mant_t a_left, a_right, b_left, b_right;
    (* multstyle = "dsp" *) logic signed [35:0] numer_a, numer_b;
    logic [36:0] magnitudes[5], merged;
    wire signed [36:0] diff = 37'(numer_a) - 37'(numer_b);
    wire [36:0] mag = $unsigned(diff < 0 ? -diff : diff);
    (* multstyle = "dsp" *) logic [31:0] square;
    logic [31:0] wx_square, wy_square, w4;
    logic [32:0] dx2, dy2;
    logic [39:0] gradient, depth_term;
    logic signed [7:0] square_exponent;
    logic [2:0] tag_q;

    function automatic logic [5:0] leading(input logic [39:0] x);
        logic [5:0] top_idx;
        logic [4:1] any_byte;
        logic [2:0] byte_idx;
        logic [7:0] b;
        for (int i=1;i<5;i++) any_byte[i] = |x[8*i+:8];
        byte_idx = any_byte[4] ? 4 : any_byte[3] ? 3 : any_byte[2] ? 2 : any_byte[1] ? 1 : 0;
        b = x[8*byte_idx+:8];
        casez (b)
            8'b1???????: top_idx = {byte_idx,3'd7};
            8'b01??????: top_idx = {byte_idx,3'd6};
            8'b001?????: top_idx = {byte_idx,3'd5};
            8'b0001????: top_idx = {byte_idx,3'd4};
            8'b00001???: top_idx = {byte_idx,3'd3};
            8'b000001??: top_idx = {byte_idx,3'd2};
            8'b0000001?: top_idx = {byte_idx,3'd1};
            default:     top_idx = {byte_idx,3'd0};
        endcase
        return top_idx;
    endfunction

    function automatic logic [15:0] rounded(input logic [36:0] value, input logic [5:0] shift);
        if (shift == 0) return 16'(value);
        return 16'((value+(37'd1 << (shift-1)))>>shift);
    endfunction

    always_comb begin
        a_right = saved_w;
        b_left = 0;
        b_right = 0;
        case (issue)
            0: a_left = saved_w;
            1: begin a_left = saved_ux; b_left = saved_u; b_right = saved_wx; end
            2: begin a_left = saved_uy; b_left = saved_u; b_right = saved_wy; end
            3: begin a_left = saved_vx; b_left = saved_v; b_right = saved_wx; end
            4: begin a_left = saved_vy; b_left = saved_v; b_right = saved_wy; end
            default: a_left = 0;
        endcase
    end

    wire [5:0] largest = leading({3'b0,merged});
    wire [5:0] largest_w2 = leading({3'b0,magnitudes[0]});
    wire [5:0] nsh = largest > 14 ? largest - 6'd14 : 6'd0;
    wire [5:0] wsh = largest_w2 > 14 ? largest_w2 - 6'd14 : 6'd0;
    wire [15:0] mantissa = rounded(magnitudes[issue], issue == 0 ? wsh : nsh);
    wire [32:0] max2 = dx2 > dy2 ? dx2 : dy2;

    wire [5:0] lhs_top = leading(gradient), rhs_top = leading(depth_term);
    wire signed [10:0] delta = 11'($signed({1'b0,lhs_top})) - 11'($signed({1'b0,rhs_top})) +
                                power + 11'(square_exponent);
    // Align the smaller leading-bit position to the larger one. Only
    // the operand with the smaller position needs a barrel shifter.
    wire depth_shifts = lhs_top >= rhs_top;
    wire [5:0] align = depth_shifts ? lhs_top-rhs_top : rhs_top-lhs_top;
    wire [39:0] aligned = (depth_shifts ? depth_term : gradient) << align;
    wire [39:0] unshifted = depth_shifts ? gradient : depth_term;
    wire lhs_less = depth_shifts ? unshifted < aligned : aligned < unshifted;
    wire signed [10:0] half_log = (delta >>> 1) - $signed({10'b0, (!delta[0] && lhs_less)});

    // At most one span is in this engine. Spend five cycles on both
    // gradient products and squaring to share their wide arithmetic.
    always_ff @(posedge clk) begin
        out_valid <= !reset && state == COMPARE;
        product_valid <= !reset && state == PRODUCTS && issue < 5;
        square_valid <= !reset && state == SQUARES && issue < 5;
        if (reset) begin
            state <= IDLE;
            issue <= 0;
        end else case (state)
            IDLE: if (valid) begin
                state <= PRODUCTS;
                issue <= 0;
                saved_w <= w; saved_u <= u; saved_v <= v;
                saved_wx <= wx; saved_wy <= wy;
                saved_ux <= ux; saved_uy <= uy;
                saved_vx <= vx; saved_vy <= vy;
                merged <= 0;
                limit_size <= 4'd3 + {1'b0,base_size};
                power <= (11'(uv_exponent) - 11'(w_exponent) +
                          $signed({8'b0,base_size}) - 11'sd13) <<< 1;
                bias_squared <= bias * bias;
                tag_q <= tag;
            end
            PRODUCTS: begin
                if (issue < 5) begin
                    numer_a <= a_left * a_right;
                    numer_b <= b_left * b_right;
                    product_index <= issue;
                    issue <= issue + 1'b1;
                end
                if (product_valid) begin
                    magnitudes[product_index] <= mag;
                    if (product_index != 0) merged <= merged | mag;
                    if (product_index == 4) begin
                        state <= SQUARES;
                        issue <= 0;
                    end
                end
            end
            SQUARES: begin
                if (issue < 5) begin
                    square <= mantissa * mantissa;
                    square_index <= issue;
                    issue <= issue + 1'b1;
                    square_exponent <= ($signed({2'b0,nsh}) - $signed({2'b0,wsh})) <<< 1;
                end
                if (square_valid) case (square_index)
                    0: w4 <= square;
                    1: wx_square <= square;
                    2: wy_square <= square;
                    3: dx2 <= {1'b0,wx_square} + {1'b0,square};
                    4: begin
                        dy2 <= {1'b0,wy_square} + {1'b0,square};
                        state <= WEIGHT;
                    end
                    default: ;
                endcase
            end
            WEIGHT: begin
                gradient <= max2 * bias_squared;
                depth_term <= 40'(w4);
                state <= COMPARE;
            end
            COMPARE: begin
                if (depth_term == 0 || gradient == 0 || half_log < 0)
                    reduction <= 0;
                else if (half_log > $signed({7'b0,limit_size}))
                    reduction <= limit_size;
                else reduction <= half_log[3:0];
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

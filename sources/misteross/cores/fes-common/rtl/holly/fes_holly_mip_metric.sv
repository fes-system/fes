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
    output logic out_valid,
    output logic [2:0] out_tag,
    output logic [3:0] reduction
);
    logic [6:0] tokens;
    logic [3:0] limits[6];
    logic [2:0] tags[7];
    logic signed [10:0] powers[6];
    logic [3:0] bias_pipe[4];
    logic [7:0] bias_squared;
    assign out_valid = tokens[6];
    assign out_tag = tags[6];

    always_ff @(posedge clk) begin
        tokens <= reset ? '0 : {tokens[5:0],valid};
        limits[0] <= 4'd3 + {1'b0,base_size};
        for (int i=1;i<6;i++) limits[i] <= limits[i-1];
        tags[0] <= tag;
        for (int i=1;i<7;i++) tags[i] <= tags[i-1];
        // The common normalization exponent for U*W and V*W can
        // differ from W; all quantities are compared in squared units.
        powers[0] <= (11'(uv_exponent) - 11'(w_exponent) +
                      $signed({8'b0,base_size}) - 11'sd13) <<< 1;
        for (int i=1;i<6;i++) powers[i] <= powers[i-1];
        bias_pipe[0] <= bias;
        for (int i=1;i<4;i++) bias_pipe[i] <= bias_pipe[i-1];
        bias_squared <= bias_pipe[3] * bias_pipe[3];
    end

    // Gradient of the perspective divide, times W squared. No divider
    // or square root is needed to compare against powers of two.
    (* multstyle = "dsp" *) logic signed [35:0] numer_a[4], numer_b[4];
    (* multstyle = "dsp" *) logic signed [35:0] w2;
    always_ff @(posedge clk) if (valid) begin
        numer_a[0] <= ux*w; numer_b[0] <= u*wx;
        numer_a[1] <= uy*w; numer_b[1] <= u*wy;
        numer_a[2] <= vx*w; numer_b[2] <= v*wx;
        numer_a[3] <= vy*w; numer_b[3] <= v*wy;
        w2 <= w*w;
    end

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

    logic [36:0] magnitude[4];
    logic [35:0] w2_at_magnitude;
    for (genvar n=0;n<4;n++) begin : derivative
        wire signed [36:0] diff = 37'(numer_a[n]) - 37'(numer_b[n]);
        always_ff @(posedge clk) if (tokens[0])
            magnitude[n] <= $unsigned(diff < 0 ? -diff : diff);
    end
    always_ff @(posedge clk) if (tokens[0]) w2_at_magnitude <= w2;

    wire [36:0] merged = magnitude[0] | magnitude[1] | magnitude[2] | magnitude[3];
    wire [5:0] largest = leading({3'b0,merged});
    wire [5:0] largest_w2 = leading(40'(w2_at_magnitude));
    wire [5:0] nsh = largest > 14 ? largest - 6'd14 : 6'd0;
    wire [5:0] wsh = largest_w2 > 14 ? largest_w2 - 6'd14 : 6'd0;
    logic [15:0] n_mant[4], w_mant;
    logic signed [7:0] square_exponent[4];
    function automatic logic [15:0] rounded(input logic [36:0] value, input logic [5:0] shift);
        logic [16:0] window;
        if (shift == 0) return 16'(value);
        window = 17'(value >> (shift-1'b1));
        return window[16:1] + 16'(window[0]);
    endfunction
    always_ff @(posedge clk) if (tokens[1]) begin
        for (int i=0;i<4;i++) n_mant[i] <= rounded(magnitude[i],nsh);
        w_mant <= rounded(37'(w2_at_magnitude),wsh);
        square_exponent[0] <= ($signed({2'b0,nsh}) - $signed({2'b0,wsh})) <<< 1;
    end
    always_ff @(posedge clk)
        for (int i=1;i<4;i++) square_exponent[i] <= square_exponent[i-1];

    (* multstyle = "dsp" *) logic [31:0] n2[4], w4;
    always_ff @(posedge clk) if (tokens[2]) begin
        for (int i=0;i<4;i++) n2[i] <= n_mant[i] * n_mant[i];
        w4 <= w_mant * w_mant;
    end

    wire [32:0] dx2 = {1'b0,n2[0]} + {1'b0,n2[2]};
    wire [32:0] dy2 = {1'b0,n2[1]} + {1'b0,n2[3]};
    logic [32:0] max2;
    logic [31:0] w4_at_max;
    always_ff @(posedge clk) if (tokens[3]) begin
        max2 <= dx2 > dy2 ? dx2 : dy2;
        w4_at_max <= w4;
    end

    (* multstyle = "dsp" *) logic [39:0] gradient, depth_term;
    always_ff @(posedge clk) if (tokens[4]) begin
        // Mantissas are at most 32768 after rounding, hence 40 bits suffice.
        gradient <= max2 * bias_squared;
        depth_term <= 40'(w4_at_max);
    end

    wire [5:0] lhs_top = leading(gradient), rhs_top = leading(depth_term);
    wire signed [10:0] delta = 11'($signed({1'b0,lhs_top})) - 11'($signed({1'b0,rhs_top})) +
                                powers[5] + 11'(square_exponent[3]);
    wire lhs_less = (gradient << (6'd39-lhs_top)) < (depth_term << (6'd39-rhs_top));
    wire signed [10:0] log_floor = delta >>> 1;
    wire signed [10:0] half_log = log_floor - $signed({10'b0, (!delta[0] && lhs_less)});
    always_ff @(posedge clk) if (tokens[5]) begin
        if (depth_term == 0 || gradient == 0 || half_log < 0)
            reduction <= 0;
        else if (half_log > $signed({7'b0,limits[5]}))
            reduction <= limits[5];
        else reduction <= half_log[3:0];
    end
endmodule

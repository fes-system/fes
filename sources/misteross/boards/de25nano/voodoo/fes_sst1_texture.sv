// One TMU with byte and word texels. A sample stalls the FBI at the current
// pixel. Tagged 32-byte lines retain neighboring taps. The destination
// line is separate and valid only within a triangle (each lane visited once).
module fes_sst1_texture (
    input  logic clk, reset, start, invalidate, multiply, load, advance,
    input  logic signed [16:0] x_offset, y_offset,
    input  fes_sst1_pkg::texture_t tex,
    input  logic [23:0] colour, iter_rgb,
    input  logic [7:0] iter_alpha,
    input  logic sample,
    input  logic [15:0] dest,
    input  logic [3:0] lane,
    input  logic [1:0] y,
    output logic projectable,
    output logic [47:0] denom, s_fixed, t_fixed,
    output logic [3:0] fast_level,
    output logic [1:0] negative,
    output logic done, transparent, keyed,
    output logic [23:0] rgb,
    output logic rd_valid,
    output logic [22:5] rd_addr,
    input  logic rd_ready, rd_rvalid,
    input  logic [255:0] rd_data
);
    typedef enum logic [3:0] {IDLE, ADDRESS, LOOKUP, REQUEST, RESPONSE, TAP, RESOLVE,
        FILTER_X, FILTER_Y, MODULATE, BACKGROUND, COMBINE, DONE, DIVIDE, PROJECT, PREPARE} state_t;
    state_t state;
    assign done = state == DONE;
    assign rd_valid = state == REQUEST;

    logic signed [51:0] plane [2];
    for (genvar n = 0; n < 2; n++) begin : g_st
        fes_sst1_plane #(.BITS(34)) iterator (
            .clk, .multiply, .load, .advance,
            .x_offset, .y_offset, .base(tex.start[n]), .dx(tex.dx[n]),
            .dy(tex.dy[n]), .value(plane[n])
        );
    end

    // Project the two signed S/W and T/W planes with a shared Q8.30
    // reciprocal-W divisor. Two quotient bits per clock, rounded down.
    wire signed [55:0] reciprocal;
    fes_sst1_plane #(.BITS(38)) w_iterator (
        .clk, .multiply, .load, .advance,
        .x_offset, .y_offset, .base(tex.w[0]), .dx(tex.w[1]), .dy(tex.w[2]), .value(reciprocal)
    );
    function automatic logic [33:0] magnitude(input logic [33:0] x);
        return x[33] ? -x : x;
    endfunction
    function automatic logic [33:0] larger(input logic [33:0] a,b);
        return a > b ? a : b;
    endfunction
    // Estimate footprint by the largest gradient component, in texels.
    wire [33:0] gradient = larger(larger(magnitude(tex.dx[0]),magnitude(tex.dx[1])),
                                   larger(magnitude(tex.dy[0]),magnitude(tex.dy[1])));
    logic [3:0] selected, mip_level;
    always_comb begin
        selected = tex.level;
        for (int j=1; j<=8; j++)
            if (j > int'(tex.level) && j <= int'(tex.max_level) &&
                {14'd0,gradient,16'd0} >= ({8'b0,reciprocal} << j)) selected = 4'(j);
    end
    logic [5:0] rounds;
    logic [63:0] divisor, remainder [2];
    logic [67:0] dividend [2];
    logic [31:0] quotient [2];
    logic signed [31:0] projected [2];
    // If both quotients fit in 16 bits, the first 52 dividend bits
    // are already the remainder. Skip their 26 zero quotient digits.
    wire [63:0] denominator = {8'b0,reciprocal} << selected;
    wire [51:0] absolute [2];
    wire short_divide = {12'b0,absolute[0]} < denominator && {12'b0,absolute[1]} < denominator;
    // For clamped 256-square P8, both taps above the high edge use
    // texel 255. When W >= 4096, floor(4096*(W-1)/W) is exactly 4095.
    // Limit the numerator before entering the 12-bit quotient pipeline.
    // Keep tiny denominators and possible signed quotient wrap on the
    // serial path unless both coordinates already fit.
    wire inside_s = {absolute[0],4'b0} < reciprocal;
    wire inside_t = {absolute[1],4'b0} < reciprocal;
    wire no_wrap = {18'd0,absolute[0][51:14]} < reciprocal &&
                   {18'd0,absolute[1][51:14]} < reciprocal;
    wire pair = tex.argb1555 || tex.ap88;
    assign fast_level = pair ? selected : 0;
    assign negative = pair ? {plane[1][51],plane[0][51]} : 0;
    assign projectable = reciprocal > 0 && (pair ?
        (short_divide && ~|denominator[63:48]) :
        (~|reciprocal[55:44] && ((inside_s && inside_t) || (|reciprocal[43:12] && no_wrap))));
    assign denom = pair ? denominator[47:0] : {reciprocal[43:0],4'd0};
    wire [43:0] last_fixed = reciprocal[43:0] - 44'd1;
    assign s_fixed = pair ? absolute[0][47:0] : plane[0][51] ? 0 :
                     inside_s ? {4'd0,plane[0][39:0],4'b0} : {4'd0,last_fixed};
    assign t_fixed = pair ? absolute[1][47:0] : plane[1][51] ? 0 :
                     inside_t ? {4'd0,plane[1][39:0],4'b0} : {4'd0,last_fixed};
    for (genvar n=0; n<2; n++) begin : g_divide
        assign absolute[n] = plane[n][51] ? -plane[n] : plane[n];
        wire [65:0] trial = {remainder[n],dividend[n][67:66]};
        wire [65:0] twice = {1'b0,divisor,1'b0};
        wire [65:0] half_step = trial >= twice ? trial - twice : trial;
        wire [65:0] once = {2'b0,divisor};
        always_ff @(posedge clk) begin
            if (state==PREPARE) begin
                dividend[n] <= short_divide ? 0 : {absolute[n],16'b0};
                quotient[n] <= 0;
                remainder[n] <= short_divide ? {12'b0,absolute[n]} : 0;
            end else if (state==DIVIDE) begin
                dividend[n] <= dividend[n] << 2;
                quotient[n] <= {quotient[n][29:0],trial >= twice,half_step >= once};
                remainder[n] <= 64'(half_step >= once ? half_step - once : half_step);
            end
        end
        assign projected[n] = reciprocal <= 0 ? 0 : plane[n][51] ?
                              -quotient[n] - {31'd0,|remainder[n]} : quotient[n];
    end
    function automatic logic [16:0] offset(input logic [3:0] level,input logic [1:0] aspect);
        return level == 8 && aspect == 1 ? 17'h0aaac : fes_sst1_pkg::mip_offset(level) >> aspect;
    endfunction
    wire [3:0] major = 4'd8 - mip_level;
    wire [3:0] minor = major > {2'b0,tex.aspect} ? major - {2'b0,tex.aspect} : 4'd0;
    wire [3:0] log_w = tex.projected ? (tex.s_wider ? major : minor) : tex.log_width;
    wire [3:0] log_h = tex.projected ? (tex.s_wider ? minor : major) : tex.log_height;
    wire alpha_word = tex.argb1555 || tex.ap88;
    wire wide = tex.rgb565 || alpha_word;
    wire [21:0] base = tex.base + (tex.projected ?
        ({5'd0,offset(mip_level,tex.aspect)-offset(tex.level,tex.aspect)} << wide) : 22'd0);

    // Signed texel coordinates with four fraction bits. Bilinear taps
    // straddle a texel centre. Clamp or wrap each neighbor independently.
    logic signed [31:0] u, v;
    logic [1:0] tap;
    function automatic logic [7:0] index_of(input logic signed [27:0] pos,
            input logic neighbor, clamp, input logic [3:0] bits);
        logic signed [28:0] integer_pos;
        logic [7:0] mask;
        integer_pos = 29'(pos) + (neighbor ? 29'sd1 : 29'sd0);
        mask = (8'd1 << bits) - 1'b1;
        if (clamp && integer_pos < 0) return 0;
        if (clamp && integer_pos > $signed({21'd0,mask})) return mask;
        return integer_pos[7:0] & mask;
    endfunction
    wire [7:0] s = index_of(u[31:4],tap[0],tex.clamp_s,log_w);
    wire [7:0] t = index_of(v[31:4],tap[1],tex.clamp_t,log_h);
    wire [21:0] tap_byte = base + ((({14'b0,t} << log_w) + {14'b0,s}) << wide);
    wire [21:0] location = fes_sst1_pkg::tile(tap_byte);

    // Keep the four decoded taps already in the bilinear filter. Remember
    // only their integer origin and mip level. Recompute the weights, fog,
    // colour and destination blend for each pixel, even on a hit.
    // The widest texture is 256. Wrapped coordinates only need the low
    // byte. Outside the clamped range even the neighbour hits the edge.
    function automatic logic [8:0] footprint(input logic signed [27:0] q,
                                            input logic clamp_axis);
        if (clamp_axis && q[27]) return 9'd256;
        if (clamp_axis && |q[26:8]) return 9'd257;
        return {1'b0,q[7:0]};
    endfunction
    wire [21:0] origin = {mip_level,footprint(u[31:4],tex.clamp_s),
                         footprint(v[31:4],tex.clamp_t)};
    logic [21:0] last_origin;
    logic have_taps;
    wire paired_start = state == ADDRESS && tap == 0 && tex.bilinear && alpha_word;
    wire reuse_taps = paired_start && have_taps && origin == last_origin;
    always_ff @(posedge clk) begin
        if (reset || start || invalidate || tex.palette_write || tex.ncc_write)
            have_taps <= 0;
        else if (state == ADDRESS && tap == 0) begin
            have_taps <= paired_start;
            last_origin <= origin;
        end
    end

    // In the simulator check each of the four physical sample indices,
    // independently of the compressed comparison above.
`ifdef VERILATOR
    wire [31:0] footprint_indices = {
        index_of(v[31:4],1'b1,tex.clamp_t,log_h),
        index_of(v[31:4],1'b0,tex.clamp_t,log_h),
        index_of(u[31:4],1'b1,tex.clamp_s,log_w),
        index_of(u[31:4],1'b0,tex.clamp_s,log_w)};
    logic [31:0] prior_indices;
    logic [28:0] prior_bank;
    always @(posedge clk) begin
        if (paired_start) begin
            if (reuse_taps) begin
                assert (prior_indices == footprint_indices);
                assert (prior_bank == {base,log_w,tex.argb1555,tex.ap88,tex.bilinear});
            end
            prior_indices <= footprint_indices;
            prior_bank <= {base,log_w,tex.argb1555,tex.ap88,tex.bilinear};
        end
    end
`endif
    logic [4:0] byte_index;
    // Agilex 5 MLABs store the shallow, wide array. The entire physical
    // line address is tagged so unaligned texture bases cannot alias.
    logic [4:0] slot;
    logic [31:0] valid;
    (* ramstyle = "MLAB" *) logic [272:0] cache [32];
    logic [15:0] last_dest;
    logic have_dest;
    logic [255:0] dest_data;
    // Cache indices, not expanded colours. A palette change between
    // triangles is immediately visible even when all taps hit the cache.
    (* ramstyle = "M20K" *) logic [23:0] palette [256];
    logic [255:0] defined_entries;
    logic [23:0] entry;
    logic [7:0] index_q;
    logic [15:0] word_q;
    wire [7:0] index = cache[slot][8*byte_index +: 8];
    always_ff @(posedge clk) begin
        if (reset) defined_entries <= 0;
        else if (tex.palette_write) begin
            palette[tex.palette_index] <= tex.palette_rgb;
            defined_entries[tex.palette_index] <= 1;
        end
        entry <= palette[index];
        index_q <= index;
        word_q <= cache[slot][16*byte_index[4:1] +: 16];
    end
    logic [31:0] ncc [24];
    always_ff @(posedge clk) begin
        if (reset) begin
            for (int j=0; j<24; j++) ncc[j] <= 0;
        end else if (tex.ncc_write) ncc[tex.ncc_addr] <= tex.ncc_data;
    end
    wire [4:0] table_base = tex.ncc_select ? 5'd12 : 5'd0;
    wire [7:0] luminance = ncc[table_base+{3'b0,index_q[7:6]}][8*index_q[5:4] +: 8];
    wire [23:0] decoded;
    for (genvar n=0; n<3; n++) begin : g_ncc
        wire signed [8:0] i = ncc[table_base+5'd4+{3'b0,index_q[3:2]}][9*n +: 9];
        wire signed [8:0] q = ncc[table_base+5'd8+{3'b0,index_q[1:0]}][9*n +: 9];
        wire signed [10:0] sum = $signed({3'd0,luminance}) + 11'(i) + 11'(q);
        assign decoded[n*8 +: 8] = sum < 0 ? 8'd0 : sum > 255 ? 8'hff : sum[7:0];
    end
    wire [23:0] resolved = tex.yiq ? decoded : tex.rgb565 ? {word_q[15:11],word_q[15:13],
        word_q[10:5],word_q[10:9],word_q[4:0],word_q[4:2]} : tex.argb1555 ?
        {word_q[14:10],word_q[14:12],word_q[9:5],word_q[9:7],word_q[4:0],word_q[4:2]} :
        (tex.paletted || tex.ap88) ? (defined_entries[index_q] ? entry : 24'd0) : {3{index_q}};
    wire [7:0] decoded_alpha = tex.argb1555 ? {8{word_q[15]}} : word_q[15:8];
    logic [7:0] tap_alpha [4], sampled_alpha;
    logic [2:0][7:0] taps [4], texel;
    wire [7:0] alpha = tex.flat_alpha ? tex.alpha0 : tex.inverse_alpha ? ~iter_alpha :
                       !tex.enable || tex.shade_alpha ? iter_alpha :
                       alpha_word ? sampled_alpha :
                       (tex.paletted || tex.rgb565 || tex.yiq || tex.intensity) ? 8'hff : texel[0];
    logic [2:0][11:0] top, bottom;
    logic [2:0][7:0] source;
    wire [15:0] background = dest_data[16*lane +: 16];
    wire [2:0] dither = tex.subtract_dither ? ~fes_sst1_pkg::threshold(lane[1:0],y) : 0;
    wire [2:0][7:0] replicated = {background[15:11],background[15:13],
        background[10:5],background[10:9],background[4:0],background[4:2]};
    wire [2:0][7:0] expanded = {background[15:11],dither,
        background[10:5],dither[2:1],background[4:0],dither};
    // Compare the filtered texel before local colour modulation.
    assign keyed = tex.chroma && (tex.enable ? texel : tex.other) == tex.key;
    assign transparent = tex.blend && tex.factors == 8'h51 && alpha == 0;

    function automatic logic [11:0] lerp(input logic [7:0] a,b, input logic [3:0] f);
        return (a * (12'd16 - {8'b0,f}) + b * f) & (alpha_word ? 12'hff0 : 12'hfff);
    endfunction
    wire [2:0][15:0] filtered;
    for (genvar n=0; n<3; n++) begin : g_filter
        // While RGB uses the vertical step, the blue horizontal unit is free.
        // Reuse it for alpha, then use its vertical output in MODULATE.
        wire use_alpha = n == 0 && state == FILTER_Y && alpha_word;
        always_ff @(posedge clk) begin
            if (state == FILTER_X || use_alpha) begin
                top[n] <= lerp(use_alpha ? tap_alpha[0] : taps[0][n],
                               use_alpha ? tap_alpha[1] : taps[1][n], u[3:0]);
                bottom[n] <= lerp(use_alpha ? tap_alpha[2] : taps[2][n],
                                  use_alpha ? tap_alpha[3] : taps[3][n], u[3:0]);
            end
        end
        assign filtered[n] = top[n] * (16'd16 - {12'b0,v[3:0]}) + bottom[n] * v[3:0];
    end

    // Component order is B, G, R from the least significant byte.
    function automatic logic [7:0] scale(input logic [7:0] c,a);
        return 8'((16'(a) * (16'(c) + 1'b1)) >> 8);
    endfunction
    // Interpolate RGB with the alpha plane, before blending with the
    // destination. Texture alpha is independent and survives this step.
    function automatic logic [7:0] fogged(input logic [7:0] c,target,coverage);
        logic signed [8:0] change;
        logic signed [17:0] product;
        change = $signed({1'b0,target}) - $signed({1'b0,c});
        product = change * $signed(10'd1 + {2'd0,coverage});
        return c + 8'(product >>> 8);
    endfunction
    function automatic logic [7:0] blend(input logic [7:0] fg,dst,a);
        logic [8:0] value;
        if (tex.factors == 8'h44)
            return {1'b0,fg}+{1'b0,dst} > 9'd255 ? 8'hff : fg+dst;
        if (tex.factors == 8'h02) return 8'((16'(fg) * (16'(dst)+1'b1)) >> 8);
        if (tex.factors == 8'h10) return scale(a,dst);
        if (!(alpha_word || tex.alpha_fog))
            return 8'((fg * (16'd1 + {8'b0,a}) + dst * (16'd256 - {8'b0,a})) >> 8);
        value = {1'b0,scale(a,fg)} + {1'b0,scale(~a,dst)};
        return value[8] ? 8'hff : value[7:0];
    endfunction

    // Untextured blends have an interpolated foreground at issue.
    // Reuse the same mixer for a cached destination and a later read.
    wire [2:0][7:0] shaded, local_rgb;
    for (genvar n=0; n<3; n++) begin : g_shade
        wire [7:0] light = tex.shade_rgb ? iter_rgb[8*n +: 8] : colour[8*n +: 8];
        wire [7:0] ambient = tex.fog_rgb[8*n +: 8];
        wire [7:0] fragment = tex.modulate ? scale(light,texel[n]) : texel[n];
        assign shaded[n] = tex.alpha_fog ? fogged(fragment,ambient,iter_alpha) : fragment;
        assign local_rgb[n] = tex.alpha_fog ? fogged(iter_rgb[8*n +: 8],ambient,iter_alpha) : iter_rgb[8*n +: 8];
    end
    wire [2:0][7:0] foreground = state == IDLE ? local_rgb : source;
    wire [2:0][7:0] mixed;
    for (genvar n=0; n<3; n++) begin : g_mix
        wire [2:0] bias = !tex.subtract_dither ? 3'd0 : n == 1 ? {1'b0,~dither[2:1]} : ~dither;
        wire [7:0] dest_rgb = alpha_word || tex.alpha_fog || tex.inverse_alpha ? expanded[n] :
                              replicated[n] > {5'b0,bias} ? replicated[n] - {5'b0,bias} : 8'd0;
        assign mixed[n] = blend(foreground[n],dest_rgb,alpha);
    end
    wire opaque_or_empty = !tex.blend || (tex.factors == 8'h51 && (alpha == 0 || alpha == 255));
    wire cached = have_dest && last_dest == dest;
    always_ff @(posedge clk) begin
        if (reset || start || invalidate) begin
            state <= IDLE;
            if (reset || invalidate) valid <= 0;
            have_dest <= 0;
        end else case (state)
            IDLE: if (sample) begin
                if (tex.enable && !tex.solid_rgb) state <= PREPARE;
                else if (opaque_or_empty || cached) begin
                    rgb <= opaque_or_empty ? local_rgb : mixed;
                    state <= DONE;
                end else begin
                    source <= local_rgb;
                    rd_addr <= {2'b0,dest};
                    state <= REQUEST;
                end
            end
            PREPARE: begin
                u <= 32'(plane[0] >>> (6'd18 + {2'd0,tex.level})) - (tex.bilinear ? 8 : 0);
                v <= 32'(plane[1] >>> (6'd18 + {2'd0,tex.level})) - (tex.bilinear ? 8 : 0);
                tap <= 0;
                mip_level <= selected;
                divisor <= denominator;
                rounds <= short_divide ? 8 : 34;
                state <= tex.projected ? DIVIDE : ADDRESS;
            end
            DIVIDE: begin
                rounds <= rounds - 1'b1;
                if (rounds == 1) state <= PROJECT;
            end
            PROJECT: begin
                u <= projected[0] - (tex.bilinear ? 8 : 0);
                v <= projected[1] - (tex.bilinear ? 8 : 0);
                state <= ADDRESS;
            end
            ADDRESS: begin
                rd_addr <= {1'b1,location[21:5]};
                byte_index <= location[4:0];
                slot <= location[9:5];
                state <= reuse_taps ? FILTER_X : LOOKUP;
            end
            LOOKUP: state <= valid[slot] && cache[slot][272:256] == rd_addr[21:5] ? TAP : REQUEST;
            REQUEST: if (rd_ready) state <= RESPONSE;
            RESPONSE: if (rd_rvalid) begin
                if (rd_addr[22]) begin
                    cache[slot] <= {rd_addr[21:5],rd_data};
                    valid[slot] <= 1;
                    state <= TAP;
                end else begin
                    dest_data <= rd_data;
                    last_dest <= dest;
                    have_dest <= 1;
                    state <= COMBINE;
                end
            end
            TAP: state <= RESOLVE;
            RESOLVE: begin
                taps[tap] <= resolved;
                tap_alpha[tap] <= decoded_alpha;
                tap <= tap + 1'b1;
                if (!tex.bilinear) begin
                    texel <= resolved;
                    sampled_alpha <= decoded_alpha;
                    state <= MODULATE;
                end else state <= (&tap) ? FILTER_X : ADDRESS;
            end
            FILTER_X: state <= FILTER_Y;
            FILTER_Y: begin
                for (int i=0; i<3; i++) texel[i] <= filtered[i][15:8];
                state <= MODULATE;
            end
            MODULATE: begin
                if (tex.bilinear && alpha_word) sampled_alpha <= filtered[0][15:8];
                source <= shaded;
                state <= BACKGROUND;
            end
            BACKGROUND: begin
                if (opaque_or_empty) begin
                    rgb <= source;
                    state <= DONE;
                end else if (cached) state <= COMBINE;
                else begin
                    rd_addr <= {2'b0,dest};
                    state <= REQUEST;
                end
            end
            COMBINE: begin
                rgb <= mixed;
                state <= DONE;
            end
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase
    end
endmodule

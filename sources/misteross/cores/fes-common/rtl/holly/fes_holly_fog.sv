// PVR look-up table and vertex fog before destination blending. Accepts one fragment per
// clock. Render configuration is stable until the last fragment retires.
module fes_holly_fog #(parameter int META_WIDTH = 11, parameter bit FP_DEPTH = 0) (
    input logic clk, reset,
    input logic [23:0] fog_rgb, vertex_fog_rgb,
    input logic [7:0] vertex_alpha,
    input logic [15:0] fog_density,
    input logic [6:0] table_word,
    input logic [1:0] table_wstrb,
    input logic [15:0] table_data,
    input logic valid,
    input logic [31:0] depth, argb,
    input logic [1:0] mode,
    input logic [META_WIDTH-1:0] metadata,
    output logic busy, out_valid,
    output logic [31:0] out_argb,
    output logic [META_WIDTH-1:0] out_metadata
);
    (* ramstyle = "M20K, no_rw_check" *) logic [15:0] fog_table[128];
    initial for (int i=0;i<128;i++) fog_table[i] = 0;

    logic [7:0] valid_pipe;
    // Keep source color in a small delay RAM while the coefficient is
    // calculated. A fixed five-clock separation allows one read and one
    // write each clock, even across bubbles, without a same-address access.
    (* ramstyle = "M20K, no_rw_check" *) logic [33:0] source_colors[8];
    logic [2:0] source_slot;
    logic [33:0] color_s5, color_s6;
    logic [META_WIDTH-1:0] meta_pipe[8];
    assign busy = |valid_pipe;
    assign out_valid = valid_pipe[7];
    assign out_metadata = meta_pipe[7];
    always_ff @(posedge clk) begin
        valid_pipe <= reset ? '0 : {valid_pipe[6:0],valid};
        meta_pipe[0] <= metadata;
        for (int j=1;j<8;j++) meta_pipe[j] <= meta_pipe[j-1];
        source_slot <= reset ? 3'd0 : source_slot + 1'b1;
        if (!reset && valid) source_colors[source_slot] <= {mode,argb};
        if (valid_pipe[4]) color_s5 <= source_colors[source_slot - 3'd5];
        if (valid_pipe[5]) color_s6 <= color_s5;
    end

    function automatic logic [2:0] top_bit(input logic [7:0] x);
        casez (x)
            8'b1???????: return 7;
            8'b01??????: return 6;
            8'b001?????: return 5;
            8'b0001????: return 4;
            8'b00001???: return 3;
            8'b000001??: return 2;
            8'b0000001?: return 1;
            default: return 0;
        endcase
    endfunction
    logic [7:0] density_q;
    logic [5:0] level;
    logic [11:0] mantissa;
    logic zero;
    always_ff @(posedge clk) density_q <= fog_density[15:8];
    if (FP_DEPTH) begin : float_table
        // depth_fixed keeps at most k+1 significant bits. Retain the
        // same bits at the top of a 24-bit operand and apply k after
        // multiplication. A nonzero product now leads in bits 31..23.
        wire [7:0] exponent = depth[30:23];
        wire nonzero = !depth[31] && exponent>=103;
        wire saturated = exponent>134;
        wire [4:0] k = saturated ? 5'd31 : exponent[4:0] - 5'd7;
        wire [23:0] kept;
        assign kept[23] = nonzero;
        for (genvar n=0; n<23; n++) begin : fraction
            assign kept[n] = nonzero && (saturated || (depth[n] && k>=5'(23-n)));
        end
        // The saturated operand represents 2^32-256 rather than 2^32-1.
        // For each nonzero 8-bit density both products borrow one from
        // the high word and agree in bits 39:16, covering every lookup.
        logic [23:0] depth_q;
        logic [4:0] k_q,k_product;
        (* multstyle = "dsp" *) logic [31:0] product;
        logic [19:0] window;
        logic [3:0] shift_q;
        wire [3:0] shift = product[31] ? 4'd8 : {1'b0,top_bit(product[30:23])};
        wire unused_low = &{1'b0,product[10:0]};
        always_ff @(posedge clk) begin
            depth_q <= kept;
            k_q <= k;
            if (valid_pipe[0]) begin
                product <= depth_q * density_q;
                k_product <= k_q;
            end
            if (valid_pipe[1]) begin
                zero <= !(|product[31:23]);
                level <= {1'b0,k_product}+6'(shift);
                window <= product[30:11];
                shift_q <= shift;
            end
        end
        assign mantissa = 12'(window >> shift_q);
    end else begin : fixed_table
        (* multstyle = "dsp" *) logic [39:0] product;
        // Separate paired depth selection and conversion from the DSP.
        logic [31:0] depth_q;
        always_ff @(posedge clk) begin
            depth_q <= depth;
            if (valid_pipe[0]) product <= depth_q * density_q;
        end

        logic [23:0] window;
        logic [2:0] group;
        always_ff @(posedge clk) if (valid_pipe[1]) begin
            zero <= product == 0;
            if (|product[39:32]) begin window <= product[39:16]; group <= 4; end
            else if (|product[31:24]) begin window <= product[31:8]; group <= 3; end
            else if (|product[23:16]) begin window <= product[23:0]; group <= 2; end
            else if (|product[15:8]) begin window <= {product[15:0],8'd0}; group <= 1; end
            else begin window <= {product[7:0],16'd0}; group <= 0; end
        end

        wire [2:0] lead = top_bit(window[23:16]);
        assign level={group,lead};
        assign mantissa = 12'(window >> (4'd4 + {1'b0,lead}));
    end
    logic [6:0] address;
    logic [7:0] frac, table_frac;
    logic [15:0] coeff;
    wire signed [9:0] table_exp = 10'($signed(fog_density[7:0])) + $signed({4'b0,level}) - 10'sd31;
    always_ff @(posedge clk) begin
        if (valid_pipe[2]) begin
            if (zero || table_exp < 0) {address,frac} <= 0;
            else if (table_exp > 7) {address,frac} <= '1;
            else {address,frac} <= {table_exp[2:0],mantissa};
        end
        if (valid_pipe[3]) begin
            coeff <= fog_table[address];
            table_frac <= frac;
        end
        for (int byte_idx=0;byte_idx<2;byte_idx++)
            if (table_wstrb[byte_idx]) fog_table[table_word][byte_idx*8+:8] <= table_data[byte_idx*8+:8];
    end

    (* multstyle = "dsp" *) logic signed [17:0] interp_step;
    logic [7:0] interp_base;
    wire signed [8:0] delta = $signed({1'b0,coeff[7:0]}) - $signed({1'b0,coeff[15:8]});
    always_ff @(posedge clk) if (valid_pipe[4]) begin
        interp_base <= coeff[15:8];
        interp_step <= delta * $signed({1'b0,table_frac});
    end
    wire signed [17:0] interp_sum = $signed({2'b0,interp_base,8'd0}) + interp_step;
    // Match the source-color RAM latency, including bubbles. Vertex
    // fog preserves the shaded alpha used by the later blend.
    logic [7:0] vertex_pipe[6];
    always_ff @(posedge clk) begin
        vertex_pipe[0] <= vertex_alpha;
        for (int j=1; j<6; j++) vertex_pipe[j] <= vertex_pipe[j-1];
    end
    wire vertex_mode = color_s5[33:32] == 1;
    wire [7:0] factor = vertex_mode ? vertex_pipe[5] : interp_sum[15:8];
    wire [23:0] fog_color = vertex_mode ? vertex_fog_rgb : fog_rgb;
    logic [7:0] fog_alpha;
    wire unused_interp = &{1'b0,interp_sum[17:16],interp_sum[7:0]};
    always_ff @(posedge clk) if (valid_pipe[5]) fog_alpha <= factor;

    for (genvar channel=0;channel<3;channel++) begin : color
        // With X the old channel, {X,~X} is 255*X + 255.
        // Signed multiplication of (fog-X) by the factor preserves
        // the complete blend before the single rounded divide by 255.
        wire [7:0] src = color_s5[channel*8+:8];
        wire [7:0] rgb = color_s6[channel*8+:8];
        wire signed [8:0] difference = $signed({1'b0,fog_color[channel*8+:8]}) -
                                      $signed({1'b0,src});
        (* multstyle = "dsp" *) logic signed [16:0] product_q;
        // Signed P = H*256+L. Round(source+P/255) by adding H
        // and the nearest integer to (H+L)/255 in parallel.
        wire [7:0] base = rgb + product_q[15:8];
        wire signed [9:0] both = 10'($signed(product_q[16:8])) + $signed({2'd0,product_q[7:0]});
        wire up = (both[7] && both != -10'sd128) || both == 10'sd383;
        wire [7:0] quotient = base + {{6{both[9]}},both[9:8]} + 8'(up);
        always_ff @(posedge clk) begin
            if (valid_pipe[5]) begin
                product_q <= difference * $signed({1'b0,factor});
            end
            if (valid_pipe[6]) case (color_s6[33:32])
                2'd0, 2'd1: out_argb[channel*8+:8] <= quotient;
                2'd3: out_argb[channel*8+:8] <= fog_rgb[channel*8+:8];
                default: out_argb[channel*8+:8] <= color_s6[channel*8+:8];
            endcase
        end
    end
    always_ff @(posedge clk) if (valid_pipe[6])
        out_argb[31:24] <= color_s6[33:32] == 3 ? fog_alpha : color_s6[31:24];
endmodule

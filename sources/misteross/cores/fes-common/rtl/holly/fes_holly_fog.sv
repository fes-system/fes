// PVR look-up table and vertex fog before destination blending. Accepts one fragment per
// clock. Render configuration is stable until the last fragment retires.
module fes_holly_fog #(parameter int META_WIDTH = 11) (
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

    (* multstyle = "dsp" *) logic [39:0] product;
    // Separate paired depth selection and conversion from the DSP.
    logic [31:0] depth_q;
    logic [7:0] density_q;
    always_ff @(posedge clk) begin
        depth_q <= depth;
        density_q <= fog_density[15:8];
        if (valid_pipe[0]) product <= depth_q * density_q;
    end

    logic [23:0] window;
    logic [2:0] group;
    logic zero;
    always_ff @(posedge clk) if (valid_pipe[1]) begin
        zero <= product == 0;
        if (|product[39:32]) begin window <= product[39:16]; group <= 4; end
        else if (|product[31:24]) begin window <= product[31:8]; group <= 3; end
        else if (|product[23:16]) begin window <= product[23:0]; group <= 2; end
        else if (|product[15:8]) begin window <= {product[15:0],8'd0}; group <= 1; end
        else begin window <= {product[7:0],16'd0}; group <= 0; end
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
    logic [6:0] address;
    logic [7:0] frac, table_frac;
    logic [15:0] coeff;
    wire [2:0] lead = top_bit(window[23:16]);
    wire signed [9:0] table_exp = 10'($signed(fog_density[7:0])) + $signed({4'b0,group,lead}) - 10'sd31;
    wire [11:0] mantissa = 12'(window >> (4'd4 + {1'b0,lead}));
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
    wire [7:0] inverse = 8'hff-factor;
    always_ff @(posedge clk) if (valid_pipe[5]) fog_alpha <= factor;

    for (genvar channel=0;channel<3;channel++) begin : color
        (* multstyle = "dsp" *) logic [15:0] own_product, fog_product;
        wire [15:0] sum = own_product + fog_product + 16'd127;
        // Exact unsigned /255 for the bounded rounded blend numerator.
        wire [16:0] rounded = {1'b0,sum} + 17'(sum[15:8]) + 17'd1;
        wire unused_round = &{1'b0,rounded[16],rounded[7:0]};
        always_ff @(posedge clk) begin
            if (valid_pipe[5]) begin
                own_product <= color_s5[channel*8+:8] * inverse;
                fog_product <= fog_color[channel*8+:8] * factor;
            end
            if (valid_pipe[6]) case (color_s6[33:32])
                2'd0, 2'd1: out_argb[channel*8+:8] <= rounded[15:8];
                2'd3: out_argb[channel*8+:8] <= fog_rgb[channel*8+:8];
                default: out_argb[channel*8+:8] <= color_s6[channel*8+:8];
            endcase
        end
    end
    always_ff @(posedge clk) if (valid_pipe[6])
        out_argb[31:24] <= color_s6[33:32] == 3 ? fog_alpha : color_s6[31:24];
endmodule

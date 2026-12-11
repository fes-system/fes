// Point-filter addressing only. Clamp and repeat are independently selected
// by the immutable material context; no mirror/flip policy is assumed.
module holly_fp32_point_index #(parameter bit CLAMP_ONLY = 1'b0) (
    input  logic [31:0] projected,
    input  logic [3:0] size_log,
    input  logic clamp_to_edge,
    output logic finite, valid,
    output logic [9:0] index
);
    if (CLAMP_ONLY) begin : clamp_only
        // This arm is selected only when the immutable context clamps.
        // On 0 <= u < 1, just shift the normal significand by the
        // exponent and texture size. No repeat fraction or negative jam.
        wire [7:0] exponent = projected[30:23];
        // A nonzero non-saturated texel is possible only for exponents
        // 117..126 because size_log<=10. Compare the upper nibble and
        // subtract the four-bit gap to 1.0, using only the top ten bits.
        wire [4:0] kept={1'b0,size_log} - {1'b0,~exponent[3:0]};
        wire in_fraction=exponent[7:4]==4'h7 && !kept[4];
        wire [9:0] significand={1'b1,projected[22:14]};
        wire [9:0] positive_fraction = in_fraction ? significand >> (4'd9 - kept[3:0]) : 10'd0;
        wire [9:0] last_texel = 10'h3ff >> (4'd10 - size_log);
        assign finite = exponent != 8'hff;
        assign valid = finite && size_log >= 4'd3 && size_log <= 4'd10;
        assign index = !valid || projected[31] || exponent == 0 ? 10'd0 :
                       exponent >= 8'd127 ? last_texel : positive_fraction;
        wire unused_clamp_to_edge = &{1'b0, clamp_to_edge};
    end else begin : general_index
        logic [9:0] repeat_index;
        holly_fp32_repeat_index repeat_path (.projected,.size_log,.finite,.valid,.index(repeat_index));
        always_comb begin
            index=repeat_index;
            if (valid && clamp_to_edge) begin
                if (projected[31]) index=0;
                else if (projected[30:23]>=8'd127) index=10'h3ff>>(4'd10-size_log);
            end
        end
    end
endmodule

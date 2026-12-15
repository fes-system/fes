// Private arithmetic prototype. A legal nonzero denominator has at
// least one of bits 25:23 set, and each numerator magnitude <= den*2^17.
/* verilator lint_off DECLFILENAME */
module uv_reciprocal_pipe(
    input logic clk, reset, advance, input_valid,
    input logic [25:0] denominator,
    input logic [1:0][44:0] numerator,
    output logic output_valid, output_zero,
    output logic [1:0][17:0] uv
);
    /* verilator lint_on DECLFILENAME */
    logic [8:0] valid;
    assign output_valid = valid[8];
    wire [1:0] normalize_shift = denominator[25] ? 2'd0 : denominator[24] ? 2'd1 : 2'd2;
    wire [25:0] normalized = denominator << normalize_shift;
    (* ramstyle = "M20K" *) logic [24:0] seeds [512];
    initial $readmemh("uv-reciprocal.hex", seeds);
    logic [24:0] r0, r0_product, r0_delta;
    logic [25:0] norm0;
    (* multstyle = "dsp" *) logic [50:0] seed_product;
    (* multstyle = "dsp" *) logic [50:0] newton_product;
    wire [25:0] missing = 26'd33554432 - (26'(seed_product >> 25) + 26'(|seed_product[24:0]));
    logic [25:0] reciprocal;
    logic [25:0] den [8];
    logic [1:0] shift [5];
    logic [1:0][43:0] magnitude [7];
    logic [1:0] negative [8];
    always_ff @(posedge clk) begin
        if (reset) valid <= '0;
        else if (advance) valid <= {valid[7:0], input_valid};
        if (advance) begin
            output_zero <= den[7] == 0;
            r0 <= seeds[normalized[24:16]];
            norm0 <= normalized;
            seed_product <= norm0 * r0;
            r0_product <= r0;
            newton_product <= r0_product * missing;
            r0_delta <= r0_product;
            reciprocal <= {1'b0, r0_delta} + 26'(newton_product >> 25);
            den[0] <= denominator;
            shift[0] <= normalize_shift;
            for (int i = 1; i < 8; ++i) begin
                den[i] <= den[i-1];
                negative[i] <= negative[i-1];
            end
            for (int i = 1; i < 7; ++i) magnitude[i] <= magnitude[i-1];
            for (int i = 1; i < 5; ++i) shift[i] <= shift[i-1];
        end
    end
    for (genvar n = 0; n < 2; ++n) begin : axis
        (* multstyle = "dsp" *) logic [47:0] product_lo, product_hi;
        wire [47:0] product_upper = product_hi + {22'b0, product_lo[47:22]};
        wire unused_product_bits = &{1'b0,product_lo[21:0],product_upper[47:46],product_upper[25:0]};
        logic [17:0] qhat, q_mul, q_remainder;
        (* multstyle = "dsp" *) logic [43:0] q_times_den;
        logic [43:0] residual;
        wire [17:0] corrected = q_remainder + 18'(residual >= {18'b0,den[7]});
        always_ff @(posedge clk) if (advance) begin
            negative[0][n] <= numerator[n][44];
            magnitude[0][n] <= numerator[n][44] ? -44'(numerator[n]) : 44'(numerator[n]);
            product_lo <= magnitude[3][n][21:0] * reciprocal;
            product_hi <= magnitude[3][n][43:22] * reciprocal;
            case (shift[4])
                2'd0: qhat <= product_upper[45:28];
                2'd1: qhat <= product_upper[44:27];
                default: qhat <= product_upper[43:26];
            endcase
            q_times_den <= qhat * den[5];
            q_mul <= qhat;
            residual <= magnitude[6][n] - q_times_den;
            q_remainder <= q_mul;
            uv[n] <= den[7] == 0 ? 18'd0 : negative[7][n] ? -corrected : corrected;
        end
    end
endmodule

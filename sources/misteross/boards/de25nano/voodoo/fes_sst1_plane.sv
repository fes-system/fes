// One edge equation or colour gradient. X and Y offsets are signed 12.4
// differences. Use two registered products once at the clipped origin, then
// advance by addition only. Keep the four extra fractional bits until output.
module fes_sst1_plane #(
    parameter int BITS = 17
) (
    input  logic clk, multiply, load, advance, next_row, skip_beat,
    input  logic signed [16:0] x_offset, y_offset,
    input  logic signed [BITS-1:0] base, dx, dy,
    output logic signed [BITS+17:0] value
);
    logic signed [BITS+16:0] x_product, y_product;
    typedef logic signed [BITS+17:0] accumulator;
    accumulator row;
    wire accumulator first = x_product + y_product + (accumulator'(base) <<< 4);
    wire accumulator below = row + (accumulator'(dy) <<< 4);
    wire accumulator step = skip_beat ? (accumulator'(dx) <<< 8) : (accumulator'(dx) <<< 4);

    always_ff @(posedge clk) begin
        if (multiply) begin
            x_product <= x_offset * dx;
            y_product <= y_offset * dy;
        end
        if (load) begin
            row <= first;
            value <= first;
        end else if (advance) begin
            if (next_row) row <= below;
            value <= next_row ? below : value + step;
        end
    end
endmodule

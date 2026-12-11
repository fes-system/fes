// Both the full divider and the bilinear stream use this voter. It accepts
// one sample per four steps, with at most two results in flight. Backpressure
// stalls its pipeline, so it cannot accept a third outstanding sample.
//
// A sorted triangle can reuse the even/even sample's projected mip for the
// rest of a 2x2 quad. A clipped or uncovered anchor leaves the local vote in
// charge. An inconclusive local vote keeps the triangle's affine level.
module fes_holly_quad_lod (
    input  logic clk, clear, claim, consume, enable,
    input  logic [9:0] position,  // Tile-local {y[4:0],x[4:0]} at issue
    input  logic trusted,
    input  logic [3:0] local_level, affine,
    output logic [3:0] selected_level
);
    logic [15:0] valid;
    logic [3:0] active_row;
    logic [3:0] levels[16];
    logic [9:0] pending[2];
    logic rd, wr;
    wire [9:0] held = pending[rd];
    wire [3:0] cx = held[4:1], cy = held[9:6];
    wire anchor = !(held[5] || held[0]);
    wire hit = valid[cx] && cy == active_row;

    assign selected_level = !enable ? local_level :
                            !anchor && hit ? levels[cx] :
                            trusted ? local_level : affine;

    always_ff @(posedge clk) begin
        if (clear) begin
            valid <= 0;
            rd <= 0;
            wr <= 0;
        end else begin
            if (claim) begin
                pending[wr] <= position;
                wr <= ~wr;
            end
            if (consume) begin
                rd <= ~rd;
                if (enable && anchor) begin
                    if ((|valid) && active_row == cy)
                        valid[cx] <= trusted;
                    else begin
                        active_row <= cy;
                        valid <= trusted ? (16'b1 << cx) : 16'b0;
                    end
                    if (trusted) levels[cx] <= local_level;
                end
            end
        end
    end
`ifdef VERILATOR
    logic [1:0] count;
    always_ff @(posedge clk) begin
        if (clear) count <= 0;
        else begin
            if (claim) assert(count < 2 || consume);
            if (consume) assert(count > 0);
            count <= count + 2'(claim) - 2'(consume);
        end
    end
`endif
endmodule

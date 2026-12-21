// Both the full divider and the bilinear stream use this voter. It accepts
// one sample per four steps, with three pending positions at peak.
// Four physical slots let a stalled head remain distinct from the tail.

// A sorted triangle shares the covered even/even sample's selected mip
// across a 2x2 quad, including its affine fallback. Without that anchor,
// each covered sample uses its own vote or falls back to the affine level.
module fes_holly_quad_lod (
    input  logic clk, clear, claim, consume, enable,
    input  logic [9:0] position,  // Tile-local {y[4:0],x[4:0]} at issue
    input  logic trusted,
    input  logic [3:0] local_level, affine,
    output logic [3:0] selected_level
);
    logic [15:0] valid;
    logic [3:0] active_row;
    logic [8:0] pending[4];
    logic [1:0] rd, wr;
    wire [8:0] held = pending[rd];
    wire [3:0] cx = held[4:1], cy = held[8:5];
    wire anchor = held[0];
    wire same_row = active_row==cy;
    wire hit = valid[cx] && same_row;
    wire store = !clear && consume && enable && anchor;
    wire [15:0] column = 16'd1 << cx;

    // A write always belongs to an anchor, which ignores the RAM output.
    (* ramstyle = "MLAB, no_rw_check" *) logic [3:0] levels[16];
    wire [3:0] level_head = levels[cx];
    always_ff @(posedge clk) if (store) levels[cx] <= trusted ? local_level : affine;

    assign selected_level = !enable ? local_level :
                            !anchor && hit ? level_head :
                            trusted ? local_level : affine;

    always_ff @(posedge clk) begin
        if (clear) begin
            valid <= 0;
            rd <= 0;
            wr <= 0;
        end else begin
            if (claim) begin
                pending[wr] <= {position[9:6],position[4:1],!(position[5]||position[0])};
                wr <= wr + 1'b1;
            end
            if (consume) begin
                rd <= rd + 1'b1;
                if (enable && anchor) begin
                    active_row <= cy;
                    valid <= (same_row ? valid : 16'b0) | column;
                end
            end
        end
    end
`ifdef VERILATOR
    logic [1:0] count;
    always_ff @(posedge clk) begin
        if (clear) count <= 0;
        else begin
            if (claim) assert(count < 3 || consume);
            if (consume) assert(count > 0);
            count <= count + 2'(claim) - 2'(consume);
        end
    end
`endif
endmodule

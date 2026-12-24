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
    logic [8:0] held;
    logic hit;
    wire [3:0] cx = held[4:1], cy = held[8:5];
    wire anchor = held[0];
    wire same_row = active_row==cy;
    wire store = !clear && consume && enable && anchor;
    wire [15:0] column = 16'd1 << cx;

    // Prepare the next head and its anchor hit together. A claim can
    // supply an empty queue or replace the last entry on the same edge.
    wire [8:0] issued = {position[9:6],position[4:1],!(position[5]||position[0])};
    wire [1:0] next_rd = clear ? 2'b0 : rd + 2'(consume);
    wire [8:0] next_head = !clear && claim && wr == next_rd ? issued : pending[next_rd];
    // An anchor retiring now supplies the very next sample, including
    // the first column of a new row. The level RAM stays single-ported.
    wire [3:0] next_row = store ? cy : active_row;
    wire [15:0] next_valid = clear ? 16'b0 :
        store ? ((same_row ? valid : 16'b0) | column) : valid;

    // A write always belongs to an anchor, which ignores the RAM output.
    (* ramstyle = "MLAB, no_rw_check" *) logic [3:0] levels[16];
    wire [3:0] anchor_level = trusted ? local_level : affine;
    // Read the next column alongside its hit bit. Forward the retiring
    // anchor on a collision so a RAM read during write is never observed.
    logic [3:0] level_head;
    always_ff @(posedge clk) begin
        if (store) levels[cx] <= anchor_level;
        if (store && next_head[4:1] == cx)
            level_head <= anchor_level;
        else
            level_head <= levels[next_head[4:1]];
    end

    assign selected_level = !enable ? local_level :
                            !anchor && hit ? level_head :
                            trusted ? local_level : affine;

    always_ff @(posedge clk) begin
        rd <= next_rd;
        held <= next_head;
        active_row <= next_row;
        valid <= next_valid;
        hit <= next_valid[next_head[4:1]] && next_row == next_head[8:5];
        if (clear) wr <= 0;
        else if (claim) begin
            pending[wr] <= issued;
            wr <= wr + 1'b1;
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

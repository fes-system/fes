// Intersect three half-planes with the clipped row at pixel centres.
// Produce [left,right) in increasing Y order. Empty rows also advance Y.
// No divide on the scan path. Each edge solves its boundary in parallel
// with the others while the rasterizer processes the preceding span.
module fes_sst1_spans (
    input logic clk, reset, start, negative, take,
    input logic [9:0] x0, x1, y0, y1,
    input logic [2:0][15:0] vx, vy,
    output logic valid,
    output logic [9:0] left, right, row
);
    typedef enum logic [1:0] {IDLE, SETUP, SOLVE, READY} phase_t;
    phase_t phase;
    logic [2:0] remaining;
    assign valid = phase == READY;
    wire next = valid && take && row + 1'b1 < y1;
    always_ff @(posedge clk) begin
        if (reset) phase <= IDLE;
        else if (start) begin
            row <= y0;
            phase <= SETUP;
        end else case (phase)
            SETUP: begin
                remaining <= 5;
                phase <= SOLVE;
            end
            SOLVE: begin
                remaining <= remaining - 1'b1;
                if (remaining == 1) phase <= READY;
            end
            READY: if (take) begin
                row <= row + 1'b1;
                remaining <= 5;
                phase <= next ? SOLVE : IDLE;
            end
            default: phase <= IDLE;
        endcase
    end

    logic [9:0] low [3], high [3];
    for (genvar n=0; n<3; n++) begin : g_edge
        localparam int M = (n+1)%3;
        wire signed [16:0] h = $signed(vx[M]) - $signed(vx[n]);
        wire signed [16:0] v = $signed(vy[M]) - $signed(vy[n]);
        wire signed [16:0] dx = negative ? v : -v;
        wire signed [16:0] dy = negative ? -h : h;
        wire signed [16:0] ox = 17'sd8 - $signed(vx[n]);
        wire signed [16:0] oy = $signed({3'b0,y0,4'd8}) - $signed(vy[n]);
        logic signed [33:0] px, py;
        logic signed [34:0] origin, residual;
        wire signed [34:0] distance = next ? origin + (35'(dy) <<< 4) : px + py;
        // Increasing edges include a tie, decreasing edges exclude it.
        // Both limits are ceil(numerator / (16*abs(dx))). Subtract
        // two bits at a time, saturating outside 0..1023. Start with
        // a weight of 256 pixel steps, then 64, 16, 4 and 1.
        wire [15:0] magnitude = dx < 0 ? 16'(-dx) : dx[15:0];
        wire signed [34:0] numerator = dx > 0 ? -distance : distance;
        logic [27:0] divisor;
        logic [29:0] triple;
        logic [9:0] limit;
        wire [17:0] thrice = {2'd0,magnitude} + {1'd0,magnitude,1'd0};
        wire signed [34:0] one   = residual - $signed({7'b0,divisor});
        wire signed [34:0] two   = residual - $signed({6'b0,divisor,1'b0});
        wire signed [34:0] three = residual - $signed({5'b0,triple});
        wire [1:0] digit = !three[34] ? 2'd3 : !two[34] ? 2'd2 : {1'b0,!one[34]};
        always_ff @(posedge clk) begin
            if (start) begin
                px <= ox * dx;
                py <= oy * dy;
            end
            if (phase == SETUP || next) begin
                origin <= distance;
                residual <= numerator + $signed({15'b0,magnitude,4'd0}) - 1'b1;
                divisor <= {magnitude,12'b0};
                triple <= {thrice,12'b0};
                limit <= 0;
            end else if (phase == SOLVE) begin
                divisor <= divisor >> 2;
                triple <= triple >> 2;
                limit <= {limit[7:0],digit};
                if (!three[34]) residual <= three;
                else if (!two[34]) residual <= two;
                else if (!one[34]) residual <= one;
            end
        end
        wire outside_row = dx == 0 && (origin < 0 || (origin == 0 && dy <= 0));
        assign low[n] = dx > 0 ? limit : 0;
        assign high[n] = outside_row ? 0 : dx < 0 ? limit : 10'd1023;
    end
    always_comb begin
        left = x0;
        right = x1;
        for (int i=0; i<3; i++) begin
            if (low[i] > left) left = low[i];
            if (high[i] < right) right = high[i];
        end
    end
endmodule

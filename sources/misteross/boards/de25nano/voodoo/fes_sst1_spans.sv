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
    // Each advance inserts the next row and moves five radix-four
    // stages together. A stalled span holds both its result and every
    // later row. Stop injecting after y1, then drain the pipeline.
    logic feeding, first;
    logic [9:0] issue_row;
    logic [5:0] pending;
    wire step = !valid || take;
    assign valid = pending[5];
    always_ff @(posedge clk) begin
        if (reset) begin
            feeding <= 0;
            pending <= 0;
        end else if (start) begin
            row <= y0;
            issue_row <= y0;
            pending <= 0;
            feeding <= y0 < y1;
            first <= 1;
        end else if (step) begin
            pending <= {pending[4:0],feeding};
            if (feeding) begin
                issue_row <= issue_row + 1'b1;
                feeding <= issue_row + 1'b1 < y1;
                first <= 0;
            end
            if (valid) row <= row + 1'b1;
        end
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
        logic signed [34:0] origin;
        wire signed [34:0] distance = first ? px + py : origin + (35'(dy) <<< 4);
        // Increasing edges include a tie, decreasing edges exclude it.
        // ceil(N / (16*M)) is floor((N + 16*M - 1) / 16) divided
        // by M. Clamp negative results to zero. Discarding the four
        // low bits before division leaves a 26-bit unsigned dividend
        // for every non-saturating 10-bit result.
        wire [15:0] magnitude = dx < 0 ? 16'(-dx) : dx[15:0];
        wire signed [34:0] numerator = dx > 0 ? -distance : distance;
        wire signed [34:0] biased = numerator + $signed({15'b0,magnitude,4'd0}) - 1'b1;
        logic [25:0] dividend [6];
        logic [9:0] limit [6];
        logic [5:0] outside_row, saturated;
        logic [15:0] unit_step;
        logic [17:0] triple;
        assign limit[0] = 0;
        always_ff @(posedge clk) begin
            if (start) begin
                px <= ox * dx;
                py <= oy * dy;
                unit_step <= magnitude;
                triple <= {2'd0,magnitude} + {1'd0,magnitude,1'd0};
            end
            if (step) begin
                origin <= distance;
                dividend[0] <= biased < 0 ? 0 : biased[29:4];
                saturated[0] <= !biased[34] && |biased[33:30];
                outside_row <= {outside_row[4:0],dx == 0 &&
                                (distance < 0 || (distance == 0 && dy <= 0))};
            end
        end
        // The remainder fits in 16 bits. Bring down two bits at each
        // stage. Once the quotient overflows, ignore the remainder.
        for (genvar i=0; i<5; i++) begin : g_digit
            wire [18:0] value = {1'b0,dividend[i][25:8]};
            wire [18:0] one   = value - {3'b0,unit_step};
            wire [18:0] two   = value - {2'b0,unit_step,1'b0};
            wire [18:0] three = value - {1'b0,triple};
            wire [1:0] digit = !three[18] ? 2'd3 : !two[18] ? 2'd2 : {1'b0,!one[18]};
            wire [17:0] rest = !three[18] ? three[17:0] : !two[18] ? two[17:0] :
                               !one[18] ? one[17:0] : value[17:0];
            wire overflow = saturated[i] || (i == 0 && dividend[i][25:10] >= unit_step);
            // synthesis translate_off
            always_ff @(posedge clk) if (!reset && pending[i] && !overflow)
                assert (rest < {2'b0,unit_step});
            // synthesis translate_on
            always_ff @(posedge clk) if (step) begin
                if (i < 4) dividend[i+1] <= {rest[15:0],dividend[i][7:0],2'b0};
                limit[i+1] <= {limit[i][7:0],digit};
                saturated[i+1] <= overflow;
            end
        end
        wire [9:0] result = saturated[5] ? 10'd1023 : limit[5];
        assign low[n] = dx > 0 ? result : 0;
        assign high[n] = outside_row[5] ? 0 : dx < 0 ? result : 10'd1023;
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

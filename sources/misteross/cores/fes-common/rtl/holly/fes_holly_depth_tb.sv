module fes_holly_depth_tb;
    logic clk = 0, reset = 1;
    always #1 clk <= !clk;

    logic tri_valid = 0, tri_ready, fragment_valid, fragment_ready, clip_rows;
    logic signed [2:0][25:0] tri_x, tri_y;
    logic [2:0][31:0] tri_depth;
    logic [4:0] fragment_x, fragment_y;
    logic [31:0] fragment_depth;
    logic [34:0] triangle_area;
    logic [2:0][34:0] fragment_weights;
    logic mip_setup_valid;
    logic [46:0] mip_area;
    logic signed [2:0][27:0] mip_dx, mip_dy;
    wire unused = &{1'b0, triangle_area, fragment_weights, mip_setup_valid, mip_area, mip_dx, mip_dy};
    logic unused_pair;
    logic [31:0] unused_pair_depth;
    fes_holly_triangle dut (
        .fragment_pair(unused_pair), .fragment_depth_pair(unused_pair_depth),.visibility_rows(1'b1), .discard_rows(1'b0),
        .skip_depth(1'b0), .wide_coordinates(1'b0), .span_first('0), .span_last_x('0), .*);

    int cycle = 0, fragments = 0;
    logic [63:0] coverage_signature = 0;
    always @(negedge clk) cycle <= cycle + 1;
    assign fragment_ready = cycle % 7 != 2;

    task automatic depth_at(
        input logic signed [2:0][25:0] x, y,
        input logic [2:0][31:0] z,
        input logic [4:0] at_x, at_y,
        input bit flat,
        output logic [31:0] sampled_depth
    );
        int seen = 0;
        int accepted = 0;
        logic [31:0] first_depth;
        do @(negedge clk); while (!tri_ready);
        // Keep the stimulus after the backpressure counter's falling edge.
        #0.1;
        tri_x = x;
        tri_y = y;
        tri_depth = z;
        clip_rows = flat;
        tri_valid = 1;
        @(negedge clk);
        #0.1;
        tri_valid = 0;
        while (!tri_ready) begin
            @(posedge clk);
            if (fragment_valid && fragment_ready) begin
                if (accepted == 0) first_depth = fragment_depth;
                accepted++;
                coverage_signature = {coverage_signature[57:0], coverage_signature[63:58]}
                                     ^ {54'd0, fragment_y, fragment_x};
                fragments++;
                if (flat)
                    assert (fragment_depth == first_depth)
                        else $fatal(1, "flat depth changed at (%0d,%0d): saw %h expected %h",
                                    fragment_x, fragment_y, fragment_depth, first_depth);
                if (fragment_x == at_x && fragment_y == at_y) begin
                    seen++;
                    sampled_depth = fragment_depth;
                end
            end
            @(negedge clk);
            #0.1;
        end
        assert (seen == 1 && accepted > 1) else $fatal(1, "witness missing or duplicated");
    endtask

    initial begin
        #100us;
        $fatal(1, "depth test timed out");
    end

    initial begin
        logic [31:0] front, back;
        repeat (4) @(negedge clk);
        #0.1;
        reset = 0;
        // Two tiles with overlapping City Escape road strips. The front
        // strip must win in both tiles, even though its centroid can be far
        // outside the tile. The old per-edge truncation reverses both pairs.
        depth_at({26'd1406670, -26'd868270, 26'd1448914}, {-26'd1196350, 26'd1861298, -26'd1139930},
                 {32'd49149, 32'd43217, 32'd49994}, 24, 9, 0, front);
        depth_at({-26'd605614, 26'd1406670, -26'd868270}, {26'd1988314, -26'd1196350, 26'd1861298},
                 {32'd42971, 32'd49149, 32'd43217}, 24, 9, 0, back);
        assert (front > back) else $fatal(1, "first road strip is under the farther surface");
        depth_at({26'd1930958, -26'd343982, 26'd1973202}, {-26'd1720638, 26'd1337010, -26'd1664218},
                 {32'd49149, 32'd43217, 32'd49994}, 27, 16, 0, front);
        depth_at({-26'd81326, 26'd1930958, -26'd343982}, {26'd1464026, -26'd1720638, 26'd1337010},
                 {32'd42971, 32'd49149, 32'd43217}, 27, 16, 0, back);
        assert (front > back) else $fatal(1, "second road strip is under the farther surface");
        assert (fragments == 565 && coverage_signature == 64'hd53b85d09656bf1a)
            else $fatal(1, "coverage changed: %0d %h", fragments, coverage_signature);
        // A non-axis-aligned flat triangle cannot acquire a depth slope.
        // Check the clipped row path and both edge windings.
        depth_at({26'd3, 26'd344101, 26'd1}, {26'd344103, 26'd5, 26'd2},
                 {3{32'hf1234567}}, 0, 0, 1, front);
        depth_at({26'd344101, 26'd3, 26'd1}, {26'd5, 26'd344103, 26'd2},
                 {3{32'hf1234567}}, 0, 0, 1, back);
        $display("Holly narrow reciprocal depth and coverage PASS");
        $finish;
    end
endmodule

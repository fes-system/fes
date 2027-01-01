module fes_holly_visibility_tb;
    bit clk, reset = 1, tri_valid, discard_rows, fragment_ready, depth_equal;
    bit visibility_rows = 1;
    logic tri_ready, fragment_valid;
    logic signed [2:0][25:0] tri_x = '{-26'sd131072, 26'sd1376256, -26'sd131072};
    logic signed [2:0][25:0] tri_y = '{-26'sd131072, -26'sd131072, 26'sd1376256};
    logic [2:0][31:0] tri_depth;
    logic [4:0] fragment_x, fragment_y;
    logic [31:0] fragment_depth;
    logic [34:0] unused_area;
    logic [2:0][34:0] unused_weights;
    logic unused_mip;
    logic [46:0] unused_mip_area;
    logic signed [2:0][27:0] unused_mip_dx, unused_mip_dy;
    int fragments, cycle, folded_rows;
    bit folded_edge;
    int owners[1024], owner;
    logic [31:0] depths[1024];

    initial forever #1ns clk = !clk;
    logic unused_pair;
    logic [31:0] unused_pair_depth;
    logic signed [46:0] unused_mip_difference;
    wire unused_p_available;
    wire unused_p_setup;
    wire unused_p_pending;
    wire unused_p_xy_valid;
    wire unused_p_xy_pair;
    wire [4:0] unused_p_xy_x;
    wire [4:0] unused_p_xy_y;
    fes_holly_triangle dut (
        .p_fire('0), .p_lane_ready('0), .p_available(unused_p_available), .p_setup(unused_p_setup),
        .p_pending(unused_p_pending), .p_xy_valid(unused_p_xy_valid), .p_xy_pair(unused_p_xy_pair), .p_xy_x(unused_p_xy_x),
        .p_xy_y(unused_p_xy_y),
        .drop_rows(2'b00),
        .repeat_span(1'b0),
        .mip_mul(1'b0), .mip_y(1'b0), .mip_left('0), .mip_right('0), .mip_difference(unused_mip_difference),
        .cull_mode(2'b0), .fragment_pair(unused_pair), .fragment_depth_pair(unused_pair_depth),
        .clk, .reset, .visibility_rows, .discard_rows, .tri_valid,
        .clip_rows(1'b1), .skip_depth(1'b0), .wide_coordinates(1'b0),
        .span_first(10'd0), .span_last_x(5'd31), .tri_ready, .tri_x, .tri_y, .tri_depth,
        .fragment_valid, .fragment_ready, .fragment_x, .fragment_y, .fragment_depth,
        .triangle_area(unused_area), .fragment_weights(unused_weights), .mip_setup_valid(unused_mip),
        .mip_area(unused_mip_area), .mip_dx(unused_mip_dx), .mip_dy(unused_mip_dy)
    );
    always @(posedge clk) begin
        cycle <= cycle + 1;
        folded_edge <= dut.direct_row_start;
        if (dut.direct_row_start) folded_rows <= folded_rows + 1;
        if (folded_edge) assert (dut.state == dut.WALK)
            else $fatal(1, "A direct row start did not enter the walker");
        if (!reset && fragment_valid && fragment_ready) begin
            automatic logic [9:0] pixel = {fragment_y, fragment_x};
            if (fragment_depth > depths[pixel] || (depth_equal && fragment_depth == depths[pixel])) begin
                depths[pixel] <= fragment_depth;
                owners[pixel] <= owner;
            end
        end
    end
    assign fragment_ready = cycle % 7 != 2;

    task automatic draw(input logic [31:0] depth, input int expected_fragments, expected_owner);
        automatic int initial_folded_rows = folded_rows;
        fragments = 0;
        tri_depth = {3{depth}};
        assert (tri_ready);
        tri_valid = 1;
        @(negedge clk);
        tri_valid = 0;
        do begin
            if (fragment_valid && fragment_ready) fragments++;
            @(negedge clk);
        end while (!tri_ready);
        // All three vertices enclose the entire tile. A far triangle may
        // emit nothing, and an equal-depth winner must still replace tags.
        assert (fragments == expected_fragments)
            else $fatal(1, "Expected %0d fragments, received %0d", expected_fragments, fragments);
        assert ((folded_rows > initial_folded_rows) == (expected_fragments != 0))
            else $fatal(1, "Visible rows must use direct starts and hidden rows must skip them");
        foreach (owners[p]) assert (owners[p] == expected_owner)
            else $fatal(1, "Wrong winning tag at pixel %0d", p);
    endtask

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        @(negedge clk);
        owner = 1;
        draw(32'h0050_0000, 1024, 1);
        owner = 2;
        draw(32'h000f_0000, 0, 1);
        owner = 3;
        depth_equal = 1;
        draw(32'h0050_0000, 1024, 3);

        // A draw-mode change and a new tile must both discard the floor.
        visibility_rows = 0;
        @(negedge clk);
        visibility_rows = 1;
        owner = 4;
        draw(32'h000f_0000, 1024, 3);
        discard_rows = 1;
        @(negedge clk);
        discard_rows = 0;
        foreach (depths[p]) depths[p] = 0;
        owner = 5;
        draw(32'h000f_0000, 1024, 5);
        $display("PASS conservative opaque row rejection, depth ties and invalidation");
        $finish;
    end
    initial begin
        #100us;
        $fatal(1, "Visibility test timed out");
    end
endmodule

`timescale 1ns/1ps
module fes_holly_mip_affine_tb;
    logic clk = 0;
    initial forever #5ns clk = !clk;
    logic reset = 1, valid = 0;
    logic [46:0] area;
    logic signed [2:0][27:0] ddx, ddy;
    logic signed [2:0][17:0] u, v;
    logic [2:0] base_size, tag, out_tag;
    logic [3:0] bias, reduction;
    logic ready, out_valid;
    logic [1:0] uv_half = 0;
    logic mip_mul, mip_y;
    logic signed [18:0] mip_left, mip_right;
    logic signed [46:0] mip_difference;
    // The rasterizer lends its two registered area products to U/V setup.
    wire signed [2:0][27:0] delta = mip_y ? ddy : ddx;
    always_ff @(posedge clk) if (mip_mul) begin
        assert ($signed(delta[0]) + $signed(delta[1]) + $signed(delta[2]) == 0);
        mip_difference <= $signed(delta[0]) * mip_left - $signed(delta[1]) * mip_right;
    end
    fes_holly_mip_affine dut (.*);
    task automatic submit(input logic [2:0] id);
        while (!ready) @(negedge clk);
        tag = id;
        valid = 1;
        @(negedge clk);
        valid = 0;
    endtask
    task automatic expect_result(input logic [2:0] id, input logic [3:0] level);
        for (int i=0; i<30 && !out_valid;i++) @(negedge clk);
        assert (out_valid && reduction == level && out_tag == id)
            else $fatal(1,"expected tag %0d drop %0d, got tag %0d drop %0d",id,level,out_tag,reduction);
        @(negedge clk);
        assert (!out_valid && ready) else $fatal(1,"one result per input expected");
    endtask
    initial begin
        ddx = {28'sd0,-28'sd64,28'sd64};
        ddy = {28'sd0,28'sd0,28'sd0};
        u = {18'sd0,18'sd0,18'sd16384};
        v = 0;
        area = 1024;
        base_size = 3;
        bias = 4;
        repeat (2) @(negedge clk);
        reset = 0;
        @(negedge clk);

        submit(1);
        expect_result(1,2);
        bias = 2;
        submit(2);
        expect_result(2,1);

        // At this footprint D=1 selects two finer levels than the
        // old quarter-footprint approximation. D=2 is untouched.
        ddx = {28'sd0,-28'sd512,28'sd512};
        bias = 1;
        submit(5);
        expect_result(5,1);
        bias = 2;
        submit(6);
        expect_result(6,4);

        // The first two nearest-level boundaries are sqrt(2) and sqrt(8).
        bias = 4;
        ddx = {28'sd0,-28'sd22,28'sd22}; // 22/16 texels per pixel
        submit(1);
        expect_result(1,0);
        ddx = {28'sd0,-28'sd23,28'sd23};
        submit(2);
        expect_result(2,1);
        ddx = {28'sd0,-28'sd45,28'sd45};
        submit(3);
        expect_result(3,1);
        ddx = {28'sd0,-28'sd46,28'sd46};
        submit(4);
        expect_result(4,2);

        // At D=3 the same nearest-level transition is one level finer.
        // Straddle the boundary and then verify the next level.
        bias = 3;
        ddx = {28'sd0,-28'sd45,28'sd45};
        submit(5);
        expect_result(5,0);
        ddx = {28'sd0,-28'sd46,28'sd46};
        submit(6);
        expect_result(6,1);
        ddx = {28'sd0,-28'sd92,28'sd92};
        submit(7);
        expect_result(7,2);

        bias = 4;
        ddx = 0;
        ddy = {28'sd0,-28'sd128,28'sd128};
        u = 0;
        v = {18'sd0,18'sd0,-18'sd16384};
        bias = 4;
        submit(3);
        expect_result(3,3);
        v = {3{18'sd16384}};
        submit(4);
        expect_result(4,0);

        // Both independently scaled axes preserve the narrow rational
        // footprint, including opposite derivative signs.
        ddx = {28'sd0,-28'sd32,28'sd32};
        u = {18'sd0,18'sd0,18'sd16384};
        v = {18'sd0,18'sd0,-18'sd16384};
        submit(1);
        expect_result(1,4);
        uv_half = 2'b11;
        u = {18'sd0,18'sd0,18'sd8192};
        v = {18'sd0,18'sd0,-18'sd8192};
        submit(2);
        expect_result(2,4);
        uv_half = 0;
        ddx = 0;
        area = 47'd1 << 38;
        ddy = {28'sd0,-28'sd67108864,28'sd67108864};
        v = {18'sd0,18'sd0,-18'sd16384};
        submit(5);
        expect_result(5,0);
        area = 0;
        submit(6);
        expect_result(6,0);

        area = 1024;
        submit(7);
        repeat (5) @(negedge clk);
        reset = 1;
        @(negedge clk);
        reset = 0;
        repeat (30) begin
            @(negedge clk);
            assert (!out_valid) else $fatal(1,"pre-reset result leaked");
        end
        $display("PASS affine mip signed derivatives, D adjust, range and reset");
        $finish;
    end
endmodule

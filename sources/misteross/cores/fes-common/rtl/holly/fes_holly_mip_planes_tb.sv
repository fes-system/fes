`timescale 1ns/1ps
module fes_holly_mip_planes_tb;
    logic clk = 0;
    initial forever #5ns clk = !clk;

    logic reset = 1, valid = 0, ready, out_valid;
    logic [4:0] span_dx;
    logic signed [2:0][46:0] edge_start, edge_dx, edge_dy;
    logic [2:0][23:0] z;
    logic signed [2:0][17:0] u, v;
    logic [2:0] tag, size, out_tag, out_size;
    logic [3:0] bias, out_bias;
    logic signed [7:0] w_exponent, uv_exponent;
    logic signed [17:0] ww, wx, wy, uu, ux, uy, vv, vx, vy;
    fes_holly_mip_planes dut (.*);

    task automatic send(input int scale, input logic [2:0] token);
        assert (ready) else $fatal(1,"plane input was not ready");
        edge_start[0] = 47'(100 * scale);
        edge_start[1] = 47'(120 * scale);
        edge_start[2] = 47'(140 * scale);
        edge_dx[0] = 47'(16 * scale);
        edge_dx[1] = 47'(-16 * scale);
        edge_dx[2] = 0;
        edge_dy[0] = 0;
        edge_dy[1] = 47'(20 * scale);
        edge_dy[2] = 47'(-20 * scale);
        tag = token;
        valid = 1;
        @(negedge clk);
        valid = 0;
        assert (!ready) else $fatal(1,"plane lane accepted overlapping work");
    endtask

    task automatic verify_plane(
        input logic [2:0] token,
        input logic signed [17:0] expected_w,
        input logic signed [7:0] expected_w_exp, expected_uv_exp
    );
        for (int n=0; n<48 && !out_valid; n++) @(negedge clk);
        assert (out_valid && {out_tag,out_size,out_bias} == {token,size,bias})
            else $fatal(1,"plane metadata did not arrive");
        assert ({ww,wx,wy} == {expected_w,18'd0,18'd0}
             && {uu,ux,uy} == {18'd38144,18'd2048,18'd3840}
             && {vv,vx,vy} == {18'd22528,-18'sd1024,-18'sd1280}
             && {w_exponent,uv_exponent} == {expected_w_exp,expected_uv_exp})
            else $fatal(1,"perspective midpoint or signed derivative is incorrect");
        @(negedge clk);
        assert (!out_valid && ready) else $fatal(1,"one result per input expected");
    endtask

    initial begin
        span_dx = 6;
        z = {3{24'h010000}};
        u = {-18'sd4096,18'sd8192,18'sd16384};
        v = {18'sd8192,18'sd4096,18'sd0};
        size = 5; bias = 4;
        repeat (2) @(negedge clk);
        reset = 0;
        @(negedge clk);

        send(1,3'd1);
        verify_plane(3'd1,18'sd720,0,7);
        // Same physical triangle, with all raw edge terms much larger.
        // Signed values must survive normalization using the common exponent.
        send(1<<17,3'd2);
        verify_plane(3'd2,18'sd46080,1,14);
        send(1<<17,3'd3);
        repeat (6) @(negedge clk);
        reset = 1;
        @(negedge clk);
        reset = 0;
        repeat (45) begin
            @(negedge clk);
            assert (!out_valid) else $fatal(1,"reset leaked the prior plane transaction");
        end
        send(1,3'd4);
        verify_plane(3'd4,18'sd720,0,7);
        $display("PASS shared Holly mip arithmetic, signed midpoint and reset");
        $finish;
    end
endmodule

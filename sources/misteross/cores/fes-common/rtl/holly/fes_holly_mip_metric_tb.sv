`timescale 1ns/1ps
module fes_holly_mip_metric_tb;
    logic clk = 0;
    initial forever #5ns clk = !clk;

    logic reset = 1, valid = 0, ready, out_valid;
    logic signed [17:0] w, wx, wy, u, ux, uy, v, vx, vy;
    logic signed [7:0] w_exponent, uv_exponent;
    logic [2:0] base_size, tag, out_tag;
    logic [3:0] bias, reduction;
    logic [3:0] expected [8];
    int sent = 0, received = 0;
    fes_holly_mip_metric dut (.*);

    task automatic vector(
        input logic signed [17:0] z, du_dx, dv_dy, u_origin, z_dx,
        input logic signed [7:0] grad_scale,
        input logic [3:0] tex_bias,
        input logic [2:0] size,
        input logic [3:0] wanted
    );
        while (!ready) @(negedge clk);
        w = z;
        wx = z_dx;
        wy = 0;
        u = u_origin;
        ux = du_dx;
        uy = 0;
        v = 0;
        vx = 0;
        vy = dv_dy;
        w_exponent = 0;
        uv_exponent = grad_scale;
        bias = tex_bias;
        base_size = size;
        tag = 3'(sent);
        expected[sent] = wanted;
        valid = 1;
        sent++;
        @(negedge clk);
        valid = 0;
    endtask

    always @(posedge clk) if (!reset && out_valid) begin
        assert (received < sent && out_tag == 3'(received) && reduction == expected[received])
            else $fatal(1, "mip result %0d tag=%0d drop=%0d wanted %0d",
                        received, out_tag, reduction, expected[received]);
        received <= received + 1;
    end

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        // A 64-wide texture and a 1/16-pixel U gradient produce a
        // four-texel footprint. Halving the D adjust drops one level.
        vector(16, 16384, 0, 0, 0, 0, 4, 3, 2);
        vector(16, 16384, 0, 0, 0, 0, 2, 3, 1);
        vector(16, 0, -8192, 0, 0, 1, 4, 3, 2);
        valid = 0;
        @(negedge clk);
        // Matching U and reciprocal-depth gradients cancel.
        vector(16, 1024, 0, 16384, 1, 0, 4, 3, 0);
        vector(0, 32768, 0, 0, 0, 0, 4, 3, 0);
        vector(1, 32768, 0, 0, 0, 0, 4, 0, 3);
        vector(16, 16384, 0, 0, 0, 0, 0, 3, 0);
        vector(16, 15872, 0, 0, 0, 0, 4, 3, 1);
        valid = 0;
        repeat (25) @(negedge clk);
        assert (received == sent) else $fatal(1, "mip pipeline did not drain");
        $display("PASS Holly mip footprint, D adjust, perspective and token order");
        $finish;
    end
endmodule

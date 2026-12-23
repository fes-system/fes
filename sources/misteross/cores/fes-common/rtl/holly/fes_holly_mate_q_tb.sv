module fes_holly_mate_q_tb;
    logic clk=0,reset=1,in_valid=0,out_ready=0,half_texture=0,mate_enable=0;
    logic [1:0] mate_parity=0;
    wire in_ready,out_valid;
    logic [31:0] q=0;
    logic signed [17:0] u=0,v=0;
    logic [71:0] coeff=0;
    logic signed [3:0] exponent=0;
    logic [3:0] affine=1;
    wire [3:0] result;
    logic signed [2:0] uv_adjust=0;
    logic wide_enable=0;
    logic [3:0] wide_cap=0;
    wire wide_exact,wide_retry;
    always #5 clk<=~clk;
    narrow_vote_pipe dut(.*);
    task automatic token(input int z,input logic [17:0] x,y,input bit mate,
        input logic [1:0] parity,input logic [3:0] expect_result,input bit expect_range);
        @(negedge clk);q=32'(z);u=x;v=y;mate_enable=mate;mate_parity=parity;in_valid=1;out_ready=0;
        do @(posedge clk); while(!in_ready);
        @(negedge clk);in_valid=0;
        // Each axis issues one cycle before its products are captured.
        repeat(2) @(negedge clk);
        assert(dut.both_possible==expect_range) else $fatal(1,"mate range mismatch q=%0d",z);
        for (int wait_cycle=0; wait_cycle<12 && !out_valid; wait_cycle++) @(negedge clk);
        assert(out_valid && result==expect_result) else
            $fatal(1,"q=%0d parity=%b valid=%b got %0d expect %0d",z,parity,out_valid,result,expect_result);
        if(wide_enable)
            assert(wide_exact==expect_range && !wide_retry)
                else $fatal(1,"unexpected vote confidence for %0d",wide_cap);
        // Ownership cannot change even though producer inputs do.
        repeat(4) begin
            q=q+10; mate_parity=~mate_parity;
            @(negedge clk);
            assert(out_valid && result==expect_result && !in_ready);
        end
        out_ready=1;
        @(negedge clk);out_ready=0;
    endtask
    initial begin
        repeat(3) @(negedge clk);reset=0;
        exponent=-4'sd1;coeff=72'hbff0940a7f3f3eefaf;
        token(100316,18'h01d64,18'h00cdf,0,2'b01,0,1);
        token(100316,18'h01d64,18'h00cdf,1,2'b01,1,1);
        // The same at-point numerator on the other X lane uses +dQ.
        token(100316,18'h01d64,18'h00cdf,1,2'b00,0,1);
        token(102088,18'h01298,18'h0130a,1,2'b00,0,1);
        // Signed mate goes negative on the X-left member.
        exponent=0;coeff={12'd2000,12'd0,12'd50,12'd0,12'd0,12'd0};
        token(49,18'd0,18'd0,1,2'b01,1,0);
        // Signed mate is exactly zero on the Y-upper member.
        coeff={12'd0,12'd0,12'd0,12'd2000,12'd0,12'd50};
        token(50,18'd0,18'd0,1,2'b10,1,0);
        // Half-texture scaling does not permit unsigned overflow.
        coeff={12'd0,12'd0,12'd32,12'd0,12'd0,12'd0};half_texture=1;
        token(262140,18'd0,18'd0,0,2'b00,0,1);
        token(262140,18'd0,18'd0,1,2'b00,1,0);
        // Abort between token capture and any completed result.
        @(negedge clk);q=100316;coeff=72'hbff0940a7f3f3eefaf;half_texture=0;
        exponent=-4'sd1;u=18'h01d64;v=18'h00cdf;in_valid=1;
        @(posedge clk);assert(in_ready);
        @(negedge clk); reset=1;in_valid=0;
        @(negedge clk);reset=0;
        repeat(12) @(negedge clk);
        assert(!out_valid);
        token(100316,18'h01d64,18'h00cdf,1,2'b01,1,1);
        // With normalized Q = 32768 and one U slope, 64 and 128
        // texels across give footprints of 2 and 4 texels per pixel.
        wide_enable=1;
        coeff={12'd1024,60'd0};
        wide_cap=6;
        token(557056,0,0,1,2'b00,1,1);
        // With each common UV shift the stored derivative halves.
        // The physical 64-wide footprint and the mate denominator do not.
        uv_adjust=1;
        token(557056,0,0,1,2'b00,2,1);
        coeff={12'd512,60'd0};
        token(557056,0,0,1,2'b00,1,1);
        uv_adjust=2;
        coeff={12'd256,60'd0};
        token(557056,0,0,1,2'b00,1,1);
        coeff={48'd0,12'd181,12'd0};
        token(557056,0,0,1,2'b11,0,1);
        coeff={48'd0,12'd182,12'd0};
        token(557056,0,0,1,2'b11,1,1);
        // The third common UV bit makes the same pair straddle
        // the next mip boundary. Negative bias belongs to D=1 only.
        uv_adjust=3;
        token(557056,0,0,1,2'b11,2,1);
        coeff={48'd0,12'd181,12'd0};
        token(557056,0,0,1,2'b11,1,1);
        token(557056,0,0,0,2'b11,1,0);
        uv_adjust=-3'sd1;
        token(557056,0,0,1,2'b11,1,0);
        uv_adjust=0;
        coeff={12'd1024,60'd0};
        wide_cap=7;half_texture=1;
        token(557056,0,0,1,2'b00,2,1);
        // At the nearest mip boundary, change the axis and step by
        // one Q10 unit either side of sqrt(2) * 32768 / 128.
        coeff={48'd0,12'd362,12'd0};
        token(557056,0,0,1,2'b11,0,1);
        coeff={48'd0,12'd363,12'd0};
        token(557056,0,0,1,2'b11,1,1);
        // At Q=32768, the same slope gives 4 * 2^p texels per
        // pixel. Expanding the numerator would overflow at p=2.
        uv_adjust=1;
        coeff={12'd1024,60'd0};
        token(557056,0,0,1,2'b00,3,1);
        uv_adjust=2;
        token(557056,0,0,1,2'b00,4,1);
        coeff={48'd0,-12'sd1024,12'd0};
        uv_adjust=3;
        token(557056,0,0,1,2'b11,5,1);
        // Q=262144 exceeds the old half-texture range. Dividing
        // the denominator by four restores the exact 2-texel slope.
        uv_adjust=2;
        token(786432,0,0,1,2'b11,1,1);
        // Check signed mate Q before truncating to 29 bits. At p=1
        // adding one overflows, subtracting one fits. At p=2 both fit.
        coeff={12'd1024,12'd0,12'd1,36'd0};
        uv_adjust=1;
        token(1048575,0,0,1,2'b00,1,0);
        token(1048575,0,0,1,2'b01,0,1);
        uv_adjust=2;
        token(1048575,0,0,1,2'b00,0,1);
        token(524289,0,0,1,2'b01,1,0);
        coeff={12'd1024,12'd0,-12'sd2,36'd0};
        token(524289,0,0,1,2'b00,1,0);
        // Bit 19 marks a valid sample, and bit 20 extends Q for
        // opaque 128-wide textures. A +1 mate can carry out of
        // that range before scaling and still fit with p=3.
        coeff={12'd1024,12'd0,12'd1,36'd0};
        uv_adjust=2;
        token('h180000,0,0,1,2'b00,0,1);
        token('h1fffff,0,0,1,2'b00,1,0);
        token('h1fffff,0,0,1,2'b01,0,1);
        uv_adjust=3;
        token('h1fffff,0,0,1,2'b00,0,1);
        token('h100000,0,0,1,2'b00,1,0);
        uv_adjust=1;
        token('h180000,0,0,1,2'b01,1,0);
        // D=1 moves the 128-wide footprint down by four levels. With
        // two or three normalization bits the net exponent is -2 or -1.
        // Probe both sides of sqrt(2) on each axis, then the 6/7 boundary.
        uv_adjust=-3'sd2;
        coeff={12'd1448,60'd0};
        token(557056,0,0,1,2'b00,0,1);
        coeff={12'd1449,60'd0};
        token(557056,0,0,1,2'b00,1,1);
        token(524800,0,0,1,2'b00,7,1);
        coeff={12'd1448,60'd0};
        token(524800,0,0,1,2'b00,6,1);
        uv_adjust=-3'sd1;
        coeff={48'd0,12'd724,12'd0};
        token(557056,0,0,1,2'b11,0,1);
        coeff={48'd0,12'd725,12'd0};
        token(557056,0,0,1,2'b11,1,1);
        // Shifts below two cannot represent the highest threshold.
        affine=3;
        uv_adjust=-3'sd3;
        token(557056,0,0,1,2'b11,3,0);
        uv_adjust=0;
        // Q is not representable after the 128-wide scale factor.
        affine=3;
        token(786432,0,0,1,2'b00,3,0);
        // A missing valid bit must also retain the affine result.
        coeff={12'd1024,60'd0};
        token(32768,0,0,1,2'b01,3,0);
        $display("PASS exact mate witnesses, signed/zero/overflow fallback, stalls and reset");
        $finish;
    end
endmodule

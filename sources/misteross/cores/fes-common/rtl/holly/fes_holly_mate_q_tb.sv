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
    always #5 clk<=~clk;
    narrow_vote_pipe dut(.*);
    task automatic token(input int z,input logic [17:0] x,y,input bit mate,
        input logic [1:0] parity,input logic [3:0] expect_result,input bit expect_range);
        @(negedge clk);q=32'(z);u=x;v=y;mate_enable=mate;mate_parity=parity;in_valid=1;out_ready=0;
        #1;assert(dut.mate_ok==expect_range) else $fatal(1,"mate range mismatch");
        do @(posedge clk); while(!in_ready);
        @(negedge clk);in_valid=0;
        for (int wait_cycle=0; wait_cycle<8 && !out_valid; wait_cycle++) @(negedge clk);
        assert(out_valid && result==expect_result) else
            $fatal(1,"q=%0d parity=%b valid=%b got %0d expect %0d",z,parity,out_valid,result,expect_result);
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
        repeat(8) @(negedge clk);
        assert(!out_valid);
        token(100316,18'h01d64,18'h00cdf,1,2'b01,1,1);
        $display("PASS exact mate witnesses, signed/zero/overflow fallback, stalls and reset");
        $finish;
    end
endmodule

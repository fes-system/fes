module fes_holly_quad_lod_tb;
    bit clk;
    logic clear=1, claim=0, consume=0, enable=1, trusted=0;
    logic [9:0] position=0;
    logic [3:0] local_level=0, affine=4;
    wire [3:0] selected_level;
    always #5 clk<=~clk;
    fes_holly_quad_lod dut(.*);

    task automatic issue(input logic [4:0] x,y);
        claim=1; position={y,x};
        @(negedge clk); claim=0;
    endtask
    task automatic take(input logic [3:0] level,expected,input logic known);
        local_level=level; trusted=known; consume=1;
        #1; assert(selected_level==expected)
            else $fatal(1,"got mip %0d, expected %0d",selected_level,expected);
        @(negedge clk); consume=0;
    endtask
    initial begin
        repeat (2) @(negedge clk);
        clear=0;
        // A second vote issues before a stalled anchor retires. Accept a
        // third request as the two-entry queue starts to drain.
        issue(0,12); issue(1,12);
        local_level=1; trusted=1;
        repeat (5) begin
            position=~position;
            @(negedge clk);
            assert(selected_level==1);
        end
        claim=1; position={5'd13,5'd1};
        take(1,1,1); claim=0;
        take(2,1,1);
        take(3,1,0);
        // Keep anchors for different columns in a single quad row.
        issue(30,12); take(3,3,1);
        issue(0,13); take(0,1,1);
        issue(31,13); take(0,3,1);
        // A missing anchor can require either coarser or finer sampling.
        issue(1,14); take(5,5,1);
        issue(1,14); take(2,2,1);
        issue(1,14); take(2,4,0);
        // A covered anchor with an inconclusive footprint still owns its
        // affine choice, including after a later pixel votes differently.
        issue(30,14); take(1,4,0);
        issue(31,14); take(3,4,1);
        issue(30,15); take(2,4,1);
        issue(31,15); take(1,4,0);
        issue(0,14); take(2,2,1);
        // Unsorted commands always retain their own result.
        enable=0; issue(0,15); take(5,5,0);
        // A new context invalidates history and both outstanding words.
        enable=1; issue(0,15); issue(16,16);
        clear=1; @(negedge clk); clear=0;
        issue(1,15); take(6,6,1);
        issue(0,14); take(0,0,1);
        issue(1,14); take(3,0,1);
        $display("PASS projected mip ownership, sorted quads, stalls and clear");
        $finish;
    end
endmodule

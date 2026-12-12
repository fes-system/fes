module gapc_late_pc_tb;
    bit clk,reset,kick,eligible,read_word;
    bit [30:0] previous_sequence;
    bit [31:1] pc;
    bit [8:0] read_index;
    wire word_valid;
    wire [31:0] word_data;
    initial forever #1ns clk=!clk;
    fes_dreamcast_late_pc dut(.pc({pc,1'b0}),.*);

    task automatic start(input bit [30:0] seq);
        kick=1;
        previous_sequence=seq;
        @(negedge clk);
        kick=0;
    endtask
    task automatic run_block(input int first, count);
        for (int i=first;i<first+count;i++) begin
            // Stalls between retirements must not change the selection.
            if (i%37==0) begin
                eligible=0; pc='1;
                @(negedge clk);
            end
            eligible=1; pc=31'(i);
            @(negedge clk);
        end
        eligible=0;
    endtask
    task automatic check(input bit [8:0] slot, input bit [31:0] expected);
        read_word=1; read_index=slot;
        @(negedge clk);
        assert(word_valid && word_data==expected)
            else $fatal(1,"PC word %d got %h expected %h",slot,word_data,expected);
        read_word=0;
    endtask

    initial begin
        reset=1;
        @(negedge clk);
        reset=0;
        start(0);
        run_block(0,2_110_000);
        check(0,2_110_000);
        check(1,1); // PC zero is valid, including after capacity is reached
        check(2,2*9348+1);
        check(256,2*2094732+1);
        start(8009);
        run_block(0,8463);
        check(0,8463);
        check(1,2*2333+1);
        check(2,0);
        check(256,0);
        start(8009);
        run_block(0,8464);
        check(2,2*8463+1);
        start(1);
        run_block(0,200); // cancelled gap
        start(1);
        run_block(0,33);
        check(1,0);
        reset=1;
        @(negedge clk);
        reset=0;
        check(0,0);
        check(1,0);
        $display("PASS late outside PC sampling, partial block, capacity, stalls, cancellation and reset");
        $finish;
    end
endmodule
